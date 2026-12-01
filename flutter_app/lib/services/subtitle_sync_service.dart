import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/client.dart';
import 'subtitle_service.dart';

/// 后端工具可用性（alass/ffmpeg/ffprobe，以及实验性 ASR）。
class SubsyncTools {
  final bool alass;
  final bool ffmpeg;
  final bool ffprobe;
  final bool asr;
  final String asrReason;
  final String alassVersion;

  const SubsyncTools({
    this.alass = false,
    this.ffmpeg = false,
    this.ffprobe = false,
    this.asr = false,
    this.asrReason = '',
    this.alassVersion = '',
  });

  bool get ready => alass && ffmpeg && ffprobe;

  factory SubsyncTools.fromJson(Object? raw) {
    if (raw is! Map) return const SubsyncTools();
    return SubsyncTools(
      alass: raw['alass'] == true,
      ffmpeg: raw['ffmpeg'] == true,
      ffprobe: raw['ffprobe'] == true,
      asr: raw['asr'] == true,
      asrReason: raw['asr_reason'] as String? ?? '',
      alassVersion: raw['alass_version'] as String? ?? '',
    );
  }
}

class SubsyncCacheStats {
  final int usedBytes;
  final int limitBytes;
  final int entries;

  const SubsyncCacheStats({
    this.usedBytes = 0,
    this.limitBytes = 0,
    this.entries = 0,
  });

  factory SubsyncCacheStats.fromJson(Object? raw) {
    if (raw is! Map) return const SubsyncCacheStats();
    int toInt(Object? v) => v is num ? v.toInt() : 0;
    return SubsyncCacheStats(
      usedBytes: toInt(raw['used_bytes']),
      limitBytes: toInt(raw['limit_bytes']),
      entries: toInt(raw['entries']),
    );
  }
}

class PrewarmStatus {
  final String state;
  final int done;
  final int total;
  final String lastError;
  final String nextRunAt;

  const PrewarmStatus({
    this.state = 'idle',
    this.done = 0,
    this.total = 0,
    this.lastError = '',
    this.nextRunAt = '',
  });

  bool get running => state == 'running';
  bool get authRequired => state == 'auth_required';

  factory PrewarmStatus.fromJson(Object? raw) {
    if (raw is! Map) return const PrewarmStatus();
    int toInt(Object? v) => v is num ? v.toInt() : 0;
    return PrewarmStatus(
      state: raw['state'] as String? ?? 'idle',
      done: toInt(raw['done']),
      total: toInt(raw['total']),
      lastError: raw['last_error'] as String? ?? '',
      nextRunAt: raw['next_run_at'] as String? ?? '',
    );
  }
}

/// 服务端对齐结果。offset/rate 与客户端时间轴语义一致：
/// 显示时间 = 原字幕时间 * rate + offsetMs。
class SubsyncResult {
  final int offsetMs;
  final double rate;
  final String confidence;
  final bool rateAccepted;
  final String method;
  final String engine;
  final int cueCount;
  final int audioSeconds;
  final double fitRmsMs;
  final String timingKey;
  final bool asrVerified;
  final List<String> warnings;

  const SubsyncResult({
    required this.offsetMs,
    required this.rate,
    this.confidence = 'low',
    this.rateAccepted = false,
    this.method = '',
    this.engine = '',
    this.cueCount = 0,
    this.audioSeconds = 0,
    this.fitRmsMs = 0,
    this.timingKey = '',
    this.asrVerified = false,
    this.warnings = const [],
  });

  bool get isHigh => confidence == 'high';

  bool get isLow => confidence == 'low';

  bool get isNeutral => offsetMs == 0 && (rate - 1.0).abs() < 1e-9;

  /// 只有高置信度且确有修正（≥100ms 或帧率变化）时才值得打断用户确认。
  bool get actionable =>
      isHigh && (offsetMs.abs() >= 100 || (rate - 1.0).abs() >= 1e-9);

  static SubsyncResult? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final offset = raw['offset_ms'];
    final rate = raw['rate'];
    if (offset is! num || rate is! num) return null;
    final warnings = raw['warnings'];
    return SubsyncResult(
      offsetMs: offset.round(),
      rate: rate.toDouble(),
      confidence: raw['confidence'] as String? ?? 'low',
      rateAccepted: raw['rate_accepted'] == true,
      method: raw['method'] as String? ?? '',
      engine: raw['engine'] as String? ?? '',
      cueCount: raw['cue_count'] is num ? (raw['cue_count'] as num).toInt() : 0,
      audioSeconds: raw['audio_seconds'] is num
          ? (raw['audio_seconds'] as num).toInt()
          : 0,
      fitRmsMs:
          raw['fit_rms_ms'] is num ? (raw['fit_rms_ms'] as num).toDouble() : 0,
      timingKey: raw['timing_key'] as String? ?? '',
      asrVerified: raw['asr_verified'] == true,
      warnings: warnings is List
          ? [
              for (final w in warnings)
                if (w is String) w
            ]
          : const [],
    );
  }
}

class SubsyncOutcome {
  final SubsyncResult? result;
  final String? error;
  final bool cached;
  final bool canceled;

  const SubsyncOutcome({
    this.result,
    this.error,
    this.cached = false,
    this.canceled = false,
  });

  bool get ok => result != null;
}

/// 自动校准配置/作业客户端。后端 `/config` 为准，本地 SharedPreferences
/// 只做镜像：后端暂不可用时设置页仍能展示上次的值，不阻塞播放。
class SubtitleSyncService extends ChangeNotifier {
  SubtitleSyncService._();

  static final SubtitleSyncService instance = SubtitleSyncService._();

  JavDBClient? _client;

  static void bind(JavDBClient client) => instance._client = client;

  static const _kMirror = 'subs.sync.v1';
  static const _pollInterval = Duration(milliseconds: 700);
  static const _normalTimeout = Duration(seconds: 180);
  static const _asrTimeout = Duration(seconds: 600);
  static const _maxCuesPerRequest = 5000;
  static const cacheLimitOptions = [128, 256, 512, 1024, 2048, 4096];

  bool autoSync = true;
  bool prewarm = false;
  bool asr = false;
  int cacheLimitMb = 512;

  bool backendAvailable = false;
  String? lastError;
  SubsyncTools tools = const SubsyncTools();
  SubsyncCacheStats cache = const SubsyncCacheStats();
  PrewarmStatus prewarmStatus = const PrewarmStatus();

  bool get ready => tools.ready;

  Future<void> load() async {
    await _loadMirror();
    unawaited(refreshConfig());
  }

  Future<void> _loadMirror() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      final raw = prefs.getString(_kMirror);
      if (raw == null || raw.isEmpty) return;
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return;
      autoSync = decoded['auto_sync_enabled'] as bool? ?? autoSync;
      prewarm = decoded['prewarm_enabled'] as bool? ?? prewarm;
      asr = decoded['asr_enabled'] as bool? ?? asr;
      cacheLimitMb =
          (decoded['cache_limit_mb'] as num?)?.toInt() ?? cacheLimitMb;
      notifyListeners();
    } catch (_) {}
  }

  Future<void> _saveMirror() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(
        _kMirror,
        jsonEncode({
          'auto_sync_enabled': autoSync,
          'prewarm_enabled': prewarm,
          'cache_limit_mb': cacheLimitMb,
          'asr_enabled': asr,
        }),
      );
    } catch (_) {}
  }

  void _applyConfig(Map<String, dynamic> data) {
    autoSync = data['auto_sync_enabled'] as bool? ?? autoSync;
    prewarm = data['prewarm_enabled'] as bool? ?? prewarm;
    asr = data['asr_enabled'] as bool? ?? asr;
    final limit = data['cache_limit_mb'];
    if (limit is num) {
      cacheLimitMb = limit.toInt().clamp(128, 4096);
    }
    tools = SubsyncTools.fromJson(data['tools']);
    cache = SubsyncCacheStats.fromJson(data['cache']);
    prewarmStatus = PrewarmStatus.fromJson(data['prewarm']);
  }

  Future<bool> refreshConfig() async {
    final client = _client;
    if (client == null) return false;
    try {
      final data = await client.getSubsyncConfig();
      _applyConfig(data);
      backendAvailable = true;
      lastError = null;
      unawaited(_saveMirror());
      notifyListeners();
      return true;
    } catch (e) {
      backendAvailable = false;
      lastError = _shortError(e);
      notifyListeners();
      return false;
    }
  }

  Future<String?> _push(Map<String, dynamic> patch) async {
    final client = _client;
    if (client == null) return '后端不可用';
    try {
      final data = await client.setSubsyncConfig(patch);
      _applyConfig(data);
      backendAvailable = true;
      lastError = null;
      unawaited(_saveMirror());
      notifyListeners();
      return null;
    } catch (e) {
      lastError = _shortError(e);
      notifyListeners();
      return lastError;
    }
  }

  Future<String?> setAutoSync(bool value) async {
    if (autoSync == value) return null;
    autoSync = value;
    notifyListeners();
    final err = await _push({'auto_sync_enabled': value});
    if (err != null) {
      autoSync = !value;
      notifyListeners();
    }
    return err;
  }

  Future<String?> setPrewarm(bool value) async {
    if (prewarm == value) return null;
    prewarm = value;
    notifyListeners();
    final err = await _push({'prewarm_enabled': value});
    if (err != null) {
      prewarm = !value;
      notifyListeners();
    }
    return err;
  }

  Future<String?> setCacheLimitMb(int value) async {
    final v = value.clamp(128, 4096);
    if (cacheLimitMb == v) return null;
    final prev = cacheLimitMb;
    cacheLimitMb = v;
    notifyListeners();
    final err = await _push({'cache_limit_mb': v});
    if (err != null) {
      cacheLimitMb = prev;
      notifyListeners();
    }
    return err;
  }

  Future<String?> setAsr(bool value) async {
    if (asr == value) return null;
    if (value && !tools.asr) {
      return tools.asrReason.isEmpty ? 'ASR 不可用' : tools.asrReason;
    }
    asr = value;
    notifyListeners();
    final err = await _push({'asr_enabled': value});
    if (err != null) {
      asr = !value;
      notifyListeners();
    }
    return err;
  }

  Future<bool> runPrewarm() async {
    final client = _client;
    if (client == null) return false;
    try {
      await client.runPrewarm();
      unawaited(refreshConfig());
      return true;
    } catch (e) {
      lastError = _shortError(e);
      notifyListeners();
      return false;
    }
  }

  /// 提交一次按需同步并轮询到完成。[keepPolling] 返回 false（如页面已退出）
  /// 时本地停止等待；服务端会继续跑完并落缓存。同一 timing key 并发提交
  /// 复用同一个轮询 Future。
  Future<SubsyncOutcome> submit({
    required String code,
    required String playbackSource,
    required LoadedSubtitle subtitle,
    bool Function()? keepPolling,
  }) {
    final key = SubtitleService.timingKey(
      code: code,
      playbackSource: playbackSource,
      subtitle: subtitle,
    );
    if (key.isEmpty) {
      return _submit(code, playbackSource, subtitle, keepPolling);
    }
    final existing = _pollers[key];
    if (existing != null) return existing;
    late final Future<SubsyncOutcome> future;
    future =
        _submit(code, playbackSource, subtitle, keepPolling).whenComplete(() {
      if (identical(_pollers[key], future)) _pollers.remove(key);
    });
    _pollers[key] = future;
    return future;
  }

  final Map<String, Future<SubsyncOutcome>> _pollers = {};

  Future<SubsyncOutcome> _submit(
    String code,
    String playbackSource,
    LoadedSubtitle subtitle,
    bool Function()? keepPolling,
  ) async {
    final client = _client;
    if (client == null) return const SubsyncOutcome(error: '后端不可用');
    if (subtitle.cues.isEmpty) return const SubsyncOutcome(error: '字幕为空');
    if (subtitle.cues.length > _maxCuesPerRequest) {
      return const SubsyncOutcome(error: '字幕条目过多');
    }
    try {
      final data = await client.createSubsyncJob(
        code: code,
        playbackSource: playbackSource,
        subtitleSource: subtitle.source,
        subtitleName: subtitle.name,
        lang: subtitle.lang,
        cues: [
          for (final cue in subtitle.cues)
            {
              'start_ms': cue.start.inMilliseconds,
              'end_ms': cue.end.inMilliseconds,
              'text': cue.text,
            },
        ],
      );
      final cached = SubsyncResult.fromJson(data['result']);
      if (cached != null) {
        return SubsyncOutcome(result: cached, cached: true);
      }
      var jobId = data['job_id'] as String?;
      final job = data['job'];
      if ((jobId == null || jobId.isEmpty) && job is Map) {
        jobId = job['id'] as String?;
      }
      if (jobId == null || jobId.isEmpty) {
        return const SubsyncOutcome(error: '服务端未返回作业编号');
      }
      return _poll(client, jobId, keepPolling);
    } catch (e) {
      return SubsyncOutcome(error: _shortError(e));
    }
  }

  Future<SubsyncOutcome> _poll(
    JavDBClient client,
    String jobId,
    bool Function()? keepPolling,
  ) async {
    bool alive() => keepPolling == null || keepPolling();
    final deadline = DateTime.now().add(asr ? _asrTimeout : _normalTimeout);
    var failures = 0;
    while (DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(_pollInterval);
      if (!alive()) return const SubsyncOutcome(canceled: true);
      try {
        final job = await client.getSubsyncJob(jobId);
        failures = 0;
        final state = job['state'] as String? ?? '';
        switch (state) {
          case 'done':
            final result = SubsyncResult.fromJson(job['result'] ?? job);
            return result == null
                ? const SubsyncOutcome(error: '同步结果为空')
                : SubsyncOutcome(result: result);
          case 'error':
            final msg = (job['error'] as String?)?.trim();
            return SubsyncOutcome(
                error: msg != null && msg.isNotEmpty ? msg : '同步失败');
          case 'canceled':
            return const SubsyncOutcome(canceled: true);
        }
      } catch (e) {
        failures++;
        if (failures >= 5) return SubsyncOutcome(error: _shortError(e));
      }
    }
    return const SubsyncOutcome(error: '同步超时');
  }

  static String _shortError(Object e) {
    final text = e.toString();
    return text.startsWith('Exception: ') ? text.substring(11) : text;
  }

  static String mbLabel(int bytes) =>
      '${(bytes / (1024 * 1024)).toStringAsFixed(bytes >= 100 * 1024 * 1024 ? 0 : 1)} MB';
}
