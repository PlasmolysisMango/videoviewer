import 'dart:convert';

import 'package:shared_preferences/shared_preferences.dart';

import '../api/sync_models.dart';
import 'history.dart';

const String kSyncSnapshotKey = 'sync.snapshot.v1';

/// Settings datasets mirrored across devices. Device/network-specific
/// preferences are deliberately excluded (downloads, data saver, subtitle
/// mirror, Telegram proxy).
const List<String> kSyncSettingsKeys = [
  'theme_mode',
  'subs.enabled',
  'subs.font_size',
  'subs.font_color',
  'subs.timing.v2',
  'subs.sync.ignored.v1',
  'ui.hide_watched',
];

class SyncSnapshotItem {
  final String v;
  final int t;

  SyncSnapshotItem(this.v, this.t);

  Map<String, dynamic> toJson() => {'v': v, 't': t};

  static SyncSnapshotItem? fromJson(Object? raw) {
    if (raw is! Map) return null;
    final v = raw['v'];
    if (v is! String) return null;
    return SyncSnapshotItem(v, (raw['t'] as num?)?.toInt() ?? 0);
  }
}

class SyncSnapshot {
  final String uid;
  final Map<String, SyncSnapshotItem> history;
  final Map<String, SyncSnapshotItem> settings;

  SyncSnapshot({
    required this.uid,
    required this.history,
    required this.settings,
  });

  Map<String, dynamic> toJson() => {
        'uid': uid,
        'datasets': {
          'history': history.map((k, v) => MapEntry(k, v.toJson())),
          'settings': settings.map((k, v) => MapEntry(k, v.toJson())),
        },
      };

  static SyncSnapshot? fromJson(Map<String, dynamic> raw) {
    final uid = (raw['uid'] as String?) ?? '';
    if (uid.isEmpty) return null;
    final datasets = raw['datasets'];
    Map<String, SyncSnapshotItem> decode(String name) {
      if (datasets is! Map) return {};
      final section = datasets[name];
      if (section is! Map) return {};
      final out = <String, SyncSnapshotItem>{};
      section.forEach((key, value) {
        if (key is! String) return;
        final item = SyncSnapshotItem.fromJson(value);
        if (item != null) out[key] = item;
      });
      return out;
    }

    return SyncSnapshot(
      uid: uid,
      history: decode('history'),
      settings: decode('settings'),
    );
  }
}

class SyncDiff {
  final List<SyncRecord> records;
  final Map<String, SyncSnapshotItem> historySeed;
  final Map<String, SyncSnapshotItem> settingsSeed;
  final Set<String> pendingSent;

  SyncDiff({
    required this.records,
    required this.historySeed,
    required this.settingsSeed,
    required this.pendingSent,
  });
}

class SyncData {
  static Future<SyncSnapshot?> loadSnapshot(String currentUid) async {
    if (currentUid.isEmpty) return null;
    final prefs = await SharedPreferences.getInstance();
    final raw = prefs.getString(kSyncSnapshotKey);
    if (raw == null || raw.isEmpty) return null;
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! Map<String, dynamic>) return null;
      final snapshot = SyncSnapshot.fromJson(decoded);
      if (snapshot == null || snapshot.uid != currentUid) return null;
      return snapshot;
    } catch (_) {
      return null;
    }
  }

  static Future<void> saveSnapshot(SyncSnapshot snapshot) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(kSyncSnapshotKey, jsonEncode(snapshot.toJson()));
  }

  static Future<void> clearSnapshot() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(kSyncSnapshotKey);
  }

  static Future<Map<String, int>> loadPending() async {
    final prefs = await SharedPreferences.getInstance();
    final raw = prefs.getString(HistoryService.syncPendingDeletesKey);
    if (raw == null || raw.isEmpty) return {};
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return {};
      final out = <String, int>{};
      decoded.forEach((key, value) {
        if (key is String && value is num) out[key] = value.toInt();
      });
      return out;
    } catch (_) {
      return {};
    }
  }

  static Future<void> removePending(Set<String> ids) async {
    if (ids.isEmpty) return;
    final prefs = await SharedPreferences.getInstance();
    final pending = await loadPending();
    for (final id in ids) {
      pending.remove(id);
    }
    if (pending.isEmpty) {
      await prefs.remove(HistoryService.syncPendingDeletesKey);
    } else {
      await prefs.setString(
          HistoryService.syncPendingDeletesKey, jsonEncode(pending));
    }
  }

  static Future<void> clearPending() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(HistoryService.syncPendingDeletesKey);
  }

  static SyncDiff diffHistory(
    List<HistoryEntry> local,
    Map<String, SyncSnapshotItem> snapshot,
    Map<String, int> pending, {
    bool first = false,
  }) {
    final records = <SyncRecord>[];
    final seed = <String, SyncSnapshotItem>{};
    final pendingSent = <String>{};
    final localIds = <String>{};
    for (final entry in local) {
      if (entry.id.isEmpty) continue;
      localIds.add(entry.id);
      final canonical = jsonEncode(entry.toJson());
      seed[entry.id] = SyncSnapshotItem(canonical, entry.viewedAt);
      final prev = snapshot[entry.id];
      if (first || prev == null || prev.v != canonical) {
        records.add(SyncRecord(
          dataset: 'history',
          key: entry.id,
          t: entry.viewedAt,
          value: entry.toJson(),
        ));
      }
    }
    pending.forEach((id, t) {
      if (id.isEmpty || localIds.contains(id)) return;
      records.add(SyncRecord(
        dataset: 'history',
        key: id,
        t: t,
        del: true,
      ));
      pendingSent.add(id);
    });
    return SyncDiff(
      records: records,
      historySeed: seed,
      settingsSeed: const {},
      pendingSent: pendingSent,
    );
  }

  /// Merge remote final history records into the local list using the
  /// watch-time/viewed-at maximum rule.
  static List<HistoryEntry> mergeHistory(
      List<HistoryEntry> local, List<SyncRecord> remote) {
    final byId = <String, HistoryEntry>{
      for (final entry in local)
        if (entry.id.isNotEmpty) entry.id: entry,
    };
    for (final rec in remote) {
      if (rec.dataset != 'history' || rec.key.isEmpty) continue;
      if (rec.del) {
        byId.remove(rec.key);
        continue;
      }
      if (rec.value is! Map) continue;
      final incoming =
          HistoryEntry.fromJson((rec.value as Map).cast<String, dynamic>());
      final prev = byId[rec.key];
      if (prev == null) {
        byId[rec.key] = HistoryEntry(
          id: rec.key,
          number: incoming.number,
          title: incoming.title,
          cover: incoming.cover,
          viewedAt: incoming.viewedAt,
          watchSeconds: incoming.watchSeconds,
        );
        continue;
      }
      final useIncoming = incoming.viewedAt >= prev.viewedAt;
      byId[rec.key] = HistoryEntry(
        id: rec.key,
        number: useIncoming ? incoming.number : prev.number,
        title: useIncoming ? incoming.title : prev.title,
        cover: useIncoming ? incoming.cover : prev.cover,
        viewedAt: incoming.viewedAt > prev.viewedAt
            ? incoming.viewedAt
            : prev.viewedAt,
        watchSeconds: incoming.watchSeconds > prev.watchSeconds
            ? incoming.watchSeconds
            : prev.watchSeconds,
      );
    }
    final out = byId.values.toList()
      ..sort((a, b) => b.viewedAt.compareTo(a.viewedAt));
    return out.length > HistoryService.maxEntries
        ? out.sublist(0, HistoryService.maxEntries)
        : out;
  }

  static Map<String, SyncSnapshotItem> historySnapshot(
    Map<String, SyncSnapshotItem> seed,
    List<SyncRecord> remote,
  ) {
    final out = Map<String, SyncSnapshotItem>.from(seed);
    for (final rec in remote) {
      if (rec.dataset != 'history' || rec.key.isEmpty) continue;
      if (rec.del) {
        out.remove(rec.key);
      } else {
        out[rec.key] = SyncSnapshotItem(jsonEncode(rec.value), rec.t);
      }
    }
    final keys = out.keys.toList()
      ..sort((a, b) => out[b]!.t.compareTo(out[a]!.t));
    if (keys.length > HistoryService.maxEntries) {
      for (final key in keys.sublist(HistoryService.maxEntries)) {
        out.remove(key);
      }
    }
    return out;
  }

  static Map<String, Object?> readSettings(SharedPreferences prefs) {
    final out = <String, Object?>{};
    for (final key in kSyncSettingsKeys) {
      if (!prefs.containsKey(key)) continue;
      final value = _readSetting(prefs, key);
      if (value != null) out[key] = value;
    }
    return out;
  }

  static Object? _readSetting(SharedPreferences prefs, String key) {
    switch (key) {
      case 'theme_mode':
      case 'subs.timing.v2':
      case 'subs.sync.ignored.v1':
        return prefs.getString(key);
      case 'subs.enabled':
      case 'ui.hide_watched':
        return prefs.getBool(key);
      case 'subs.font_size':
        return prefs.getDouble(key);
      case 'subs.font_color':
        return prefs.getInt(key);
    }
    return null;
  }

  static SyncDiff diffSettings(
    Map<String, Object?> current,
    Map<String, SyncSnapshotItem> snapshot,
    int now, {
    bool first = false,
  }) {
    final records = <SyncRecord>[];
    final seed = <String, SyncSnapshotItem>{};
    for (final key in kSyncSettingsKeys) {
      if (!current.containsKey(key)) continue;
      final canonical = jsonEncode(current[key]);
      final prev = snapshot[key];
      final changed = first || prev == null || prev.v != canonical;
      if (changed) {
        records.add(SyncRecord(
          dataset: 'settings',
          key: key,
          t: now,
          value: current[key],
        ));
      }
      final t = changed ? now : prev.t;
      seed[key] = SyncSnapshotItem(canonical, t);
    }
    for (final key in snapshot.keys) {
      if (!kSyncSettingsKeys.contains(key) || current.containsKey(key))
        continue;
      records.add(SyncRecord(
        dataset: 'settings',
        key: key,
        t: now,
        del: true,
      ));
    }
    return SyncDiff(
      records: records,
      historySeed: const {},
      settingsSeed: seed,
      pendingSent: const {},
    );
  }

  /// Applies only the keys touched by [remote] so concurrent local edits to
  /// other settings are not clobbered.
  static Future<void> writeRemoteSettings(
      SharedPreferences prefs, List<SyncRecord> remote) async {
    for (final rec in remote) {
      if (rec.dataset != 'settings') continue;
      if (!kSyncSettingsKeys.contains(rec.key)) continue;
      if (rec.del) {
        await prefs.remove(rec.key);
        continue;
      }
      final value = _decodeSetting(rec.key, rec.value);
      if (value == null) continue;
      switch (rec.key) {
        case 'theme_mode':
        case 'subs.timing.v2':
        case 'subs.sync.ignored.v1':
          if (value is String) await prefs.setString(rec.key, value);
        case 'subs.enabled':
        case 'ui.hide_watched':
          if (value is bool) await prefs.setBool(rec.key, value);
        case 'subs.font_size':
          if (value is num) await prefs.setDouble(rec.key, value.toDouble());
        case 'subs.font_color':
          if (value is num) await prefs.setInt(rec.key, value.toInt());
      }
    }
  }

  static Map<String, Object?> applySettings(
      Map<String, Object?> current, List<SyncRecord> remote) {
    final out = Map<String, Object?>.from(current);
    for (final rec in remote) {
      if (rec.dataset != 'settings') continue;
      if (!kSyncSettingsKeys.contains(rec.key)) continue;
      if (rec.del) {
        out.remove(rec.key);
        continue;
      }
      final value = _decodeSetting(rec.key, rec.value);
      if (value == null) continue;
      out[rec.key] = value;
    }
    return out;
  }

  static Object? _decodeSetting(String key, Object? raw) {
    switch (key) {
      case 'theme_mode':
      case 'subs.timing.v2':
      case 'subs.sync.ignored.v1':
        return raw is String ? raw : null;
      case 'subs.enabled':
      case 'ui.hide_watched':
        return raw is bool ? raw : null;
      case 'subs.font_size':
        return raw is num ? raw.toDouble() : null;
      case 'subs.font_color':
        return raw is num ? raw.toInt() : null;
    }
    return null;
  }

  static Map<String, SyncSnapshotItem> settingsSnapshot(
    Map<String, SyncSnapshotItem> seed,
    List<SyncRecord> remote,
  ) {
    final out = Map<String, SyncSnapshotItem>.from(seed);
    for (final rec in remote) {
      if (rec.dataset != 'settings') continue;
      if (!kSyncSettingsKeys.contains(rec.key)) continue;
      if (rec.del) {
        out.remove(rec.key);
      } else if (_decodeSetting(rec.key, rec.value) != null) {
        out[rec.key] = SyncSnapshotItem(jsonEncode(rec.value), rec.t);
      }
    }
    return out;
  }
}
