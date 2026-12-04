import 'dart:math';

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/client.dart';
import '../api/sync_models.dart';
import 'history.dart';
import 'logger.dart';
import 'portal_client.dart';
import 'sync_data.dart';

/// Orchestrates portal login and multi-device sync for Flutter-owned data.
///
/// Backend-owned datasets (subscriptions, Telegram channels, subtitle-sync
/// settings, credentials) are collected/applied by the local Go service; the
/// app only ships its history and settings records through `/api/sync/run`.
class SyncService extends ChangeNotifier {
  SyncService(this._client);

  final JavDBClient _client;

  static const _kBase = 'sync.portal_base';
  static const _kCookie = 'sync.portal_cookie';
  static const _kUid = 'sync.portal_uid';
  static const _kUsername = 'sync.portal_username';
  static const _kAuto = 'sync.auto_enabled';
  static const _kCredentials = 'sync.credentials_enabled';
  static const _kDevice = 'sync.device_id';
  static const _kLastAt = 'sync.last_at';
  static const _autoThrottle = Duration(seconds: 60);

  String _portalBase = 'https://47.99.132.211';
  String _cookie = '';
  String _uid = '';
  String _username = '';
  String _deviceId = '';
  bool _autoSync = true;
  bool _syncCredentials = true;
  int _lastAt = 0;
  bool _loaded = false;
  bool _syncing = false;
  String? _error;
  bool _accountMismatch = false;
  bool _authChanged = false;
  bool _telegramRestart = false;
  List<String> _warnings = const [];
  DateTime? _lastAutoAttempt;

  /// Invoked after remote records were applied; refreshes UI providers.
  Future<void> Function()? onApplied;

  String get portalBase => _portalBase;
  String get username => _username;
  String get uid => _uid;
  bool get loggedIn => _uid.isNotEmpty && _cookie.isNotEmpty;
  bool get autoSync => _autoSync;
  bool get syncCredentials => _syncCredentials;
  bool get syncing => _syncing;
  bool get loaded => _loaded;
  bool get accountMismatch => _accountMismatch;
  bool get authChanged => _authChanged;
  bool get telegramRestart => _telegramRestart;
  List<String> get warnings => _warnings;
  String? get error => _error;
  int get lastSyncAt => _lastAt;

  Future<void> load() async {
    final prefs = await SharedPreferences.getInstance();
    _portalBase = prefs.getString(_kBase) ?? _portalBase;
    _cookie = prefs.getString(_kCookie) ?? '';
    _uid = prefs.getString(_kUid) ?? '';
    _username = prefs.getString(_kUsername) ?? '';
    _autoSync = prefs.getBool(_kAuto) ?? true;
    _syncCredentials = prefs.getBool(_kCredentials) ?? true;
    _lastAt = prefs.getInt(_kLastAt) ?? 0;
    _deviceId = prefs.getString(_kDevice) ?? '';
    if (_deviceId.isEmpty) {
      _deviceId = _newDeviceId();
      await prefs.setString(_kDevice, _deviceId);
    }
    _loaded = true;
    notifyListeners();
  }

  Future<void> login(String base, String user, String password) async {
    _error = null;
    _accountMismatch = false;
    notifyListeners();
    final session = await PortalClient.login(base, user.trim(), password);
    final prefs = await SharedPreferences.getInstance();
    _portalBase = session.base;
    _cookie = session.cookie;
    _uid = session.uid;
    _username = session.username;
    await prefs.setString(_kBase, _portalBase);
    await prefs.setString(_kCookie, _cookie);
    await prefs.setString(_kUid, _uid);
    await prefs.setString(_kUsername, _username);
    notifyListeners();
    AppLogger.info('Portal login ok for ${session.username}');
    if (_deviceId.isEmpty) {
      _deviceId = _newDeviceId();
      await prefs.setString(_kDevice, _deviceId);
    }
    await syncNow(manual: true);
  }

  Future<void> logout() async {
    if (_cookie.isNotEmpty) {
      await PortalClient.logout(_portalBase, _cookie);
    }
    await _clearPortalSession();
    notifyListeners();
  }

  Future<void> _clearPortalSession() async {
    _cookie = '';
    _uid = '';
    _username = '';
    _lastAt = 0;
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_kCookie);
    await prefs.remove(_kUid);
    await prefs.remove(_kUsername);
    await prefs.remove(_kLastAt);
  }

  Future<void> setAutoSync(bool value) async {
    _autoSync = value;
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_kAuto, value);
    notifyListeners();
  }

  Future<void> setSyncCredentials(bool value) async {
    _syncCredentials = value;
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_kCredentials, value);
    notifyListeners();
  }

  /// Entry point for app start/resume. Throttled; manual runs bypass it.
  Future<void> autoSyncNow() async {
    if (!_autoSync || !loggedIn) return;
    final last = _lastAutoAttempt;
    if (last != null &&
        DateTime.now().difference(last) < _autoThrottle) {
      return;
    }
    await syncNow();
  }

  Future<void> syncNow({bool manual = false, bool forceFirst = false}) async {
    if (_syncing || !loggedIn) return;
    _syncing = true;
    _error = null;
    if (manual) _accountMismatch = false;
    notifyListeners();
    _lastAutoAttempt = DateTime.now();
    final now = DateTime.now().millisecondsSinceEpoch;
    try {
      final prefs = await SharedPreferences.getInstance();
      final snapshot = await SyncData.loadSnapshot(_uid);
      final first = forceFirst || snapshot == null;
      final history = await HistoryService.list();
      final pending = await SyncData.loadPending();
      final historyDiff = SyncData.diffHistory(
        history,
        snapshot?.history ?? const {},
        pending,
        first: first,
      );
      final currentSettings = SyncData.readSettings(prefs);
      final settingsDiff = SyncData.diffSettings(
        currentSettings,
        snapshot?.settings ?? const {},
        now,
        first: first,
      );
      final changes = [...historyDiff.records, ...settingsDiff.records];

      final result = SyncRunResult.fromJson(await _client.syncRun(
        portalBase: _portalBase,
        portalCookie: _cookie,
        deviceId: _deviceId,
        first: first,
        skipCredentials: !_syncCredentials,
        changes: changes,
      ));

      await _applyRemote(result, prefs);
      final uid = result.uid.isNotEmpty ? result.uid : _uid;
      await SyncData.saveSnapshot(SyncSnapshot(
        uid: uid,
        history: SyncData.historySnapshot(
            historyDiff.historySeed, _historyRecords(result.records)),
        settings: SyncData.settingsSnapshot(
            settingsDiff.settingsSeed, _settingsRecords(result.records)),
      ));
      await SyncData.removePending(historyDiff.pendingSent);
      _uid = uid;
      if (result.username.isNotEmpty) {
        _username = result.username;
        await prefs.setString(_kUid, uid);
        await prefs.setString(_kUsername, result.username);
      }
      _lastAt = now;
      await prefs.setInt(_kLastAt, now);
      _authChanged = result.authChanged;
      _telegramRestart = result.telegramRestart;
      _warnings = result.warnings;
      AppLogger.info('Sync ok: revision ${result.revision}, '
          '${result.records.length} remote records');
    } on SyncApiException catch (e) {
      if (e.code == 'account_mismatch') {
        _accountMismatch = true;
        _error = '本机已绑定其他门户账号，需要换绑后才能继续同步';
      } else if (e.code == 'portal_unauthorized') {
        _error = '门户登录已失效，请重新登录';
        await _clearPortalSession();
      } else {
        _error = _friendlyError(e.code);
      }
      AppLogger.warning('Sync failed: ${e.code}');
    } catch (e) {
      _error = '同步失败，请检查网络与门户地址';
      AppLogger.warning('Sync failed: $e');
    } finally {
      _syncing = false;
      notifyListeners();
    }
    final refresh = onApplied;
    if (refresh != null && _error == null) {
      try {
        await refresh();
      } catch (e) {
        AppLogger.warning('Sync refresh failed: $e');
      }
    }
  }

  List<SyncRecord> _historyRecords(List<SyncRecord> records) =>
      records.where((r) => r.dataset == 'history').toList();

  List<SyncRecord> _settingsRecords(List<SyncRecord> records) =>
      records.where((r) => r.dataset == 'settings').toList();

  Future<void> _applyRemote(
    SyncRunResult result, SharedPreferences prefs) async {
    final remoteHistory = _historyRecords(result.records);
    if (remoteHistory.isNotEmpty) {
      final merged =
          SyncData.mergeHistory(await HistoryService.list(), remoteHistory);
      await HistoryService.replaceAll(merged);
    }
    await SyncData.writeRemoteSettings(prefs, _settingsRecords(result.records));
  }

  /// Wipes the local portal binding and backend credentials, then re-syncs the
  /// new account from scratch. History/settings/subscriptions are retained.
  Future<void> rebind() async {
    if (!loggedIn) return;
    final body = await _client.syncRebind(
      portalBase: _portalBase,
      portalCookie: _cookie,
      deviceId: _deviceId,
    );
    _uid = (body['uid'] as String?) ?? '';
    _username = (body['username'] as String?) ?? _username;
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_kUid, _uid);
    await prefs.setString(_kUsername, _username);
    await SyncData.clearSnapshot();
    await SyncData.clearPending();
    _accountMismatch = false;
    _error = null;
    notifyListeners();
    await syncNow(manual: true, forceFirst: true);
  }

  String _newDeviceId() {
    final rnd = Random.secure();
    final bytes = List<int>.generate(16, (_) => rnd.nextInt(256));
    return bytes
        .map((b) => b.toRadixString(16).padLeft(2, '0'))
        .join();
  }

  String _friendlyError(String code) {
    switch (code) {
      case 'service_forbidden':
        return '门户账号没有视频库权限，请联系管理员授权';
      case 'portal_error':
        return '门户暂时不可用，请稍后再试';
      case 'sync_too_large':
        return '同步数据过大，请减少历史记录后重试';
      case 'sync_rejected':
        return '同步请求被拒绝，请确认 App 与门户版本匹配';
      case 'state_corrupt':
        return '本机同步状态损坏，请尝试换绑或重装';
      default:
        return '同步失败（$code）';
    }
  }
}