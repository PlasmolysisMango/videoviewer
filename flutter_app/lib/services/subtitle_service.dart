import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/client.dart';
import 'data_cache.dart';
import 'logger.dart';

/// 一条字幕（SRT cue）。
class SubCue {
  final Duration start;
  final Duration end;
  final String text;
  const SubCue(this.start, this.end, this.text);
}

/// 已加载的字幕（含来源信息，用于"字幕已加载"提示）。
class LoadedSubtitle {
  final String code;
  final String source;
  final String lang;
  final String name;
  final List<SubCue> cues;

  const LoadedSubtitle({
    required this.code,
    required this.source,
    required this.lang,
    required this.name,
    required this.cues,
  });

  /// 语言展示名。
  String get langLabel {
    switch (lang.toLowerCase()) {
      case 'zh':
        return '中文';
      case 'zh-cn':
        return '中文(简)';
      case 'zh-tw':
      case 'zh-hk':
        return '中文(繁)';
      case 'en':
        return '英文';
      case 'ja':
      case 'jp':
        return '日文';
      case 'ko':
        return '韩文';
      default:
        return lang.toUpperCase();
    }
  }
}

/// 时间轴修正的来源：手动调整永远优先于服务端自动校准。
enum TimingSource { none, server, manual }

/// 某个「视频 + 播放源 + 字幕」组合的时间轴修正。
/// 显示时间 = 原字幕时间 * rate + offsetMs。rate 用于修正 23.976/25 等帧率差。
class SubtitleTiming {
  final int offsetMs;
  final double rate;
  final TimingSource source;

  const SubtitleTiming({
    this.offsetMs = 0,
    this.rate = 1.0,
    this.source = TimingSource.none,
  });

  static const neutral = SubtitleTiming();

  bool get isNeutral => offsetMs == 0 && (rate - 1.0).abs() < 1e-9;

  SubtitleTiming copyWith({
    int? offsetMs,
    double? rate,
    TimingSource? source,
  }) =>
      SubtitleTiming(
        offsetMs: offsetMs ?? this.offsetMs,
        rate: rate ?? this.rate,
        source: source ?? this.source,
      );

  /// 当前播放进度 → 原字幕时间（用于查找 cue）。
  Duration sourcePosition(Duration playerPosition) {
    final us = (playerPosition.inMicroseconds - offsetMs * 1000) / rate;
    return Duration(microseconds: us.round());
  }

  /// 原字幕时间 → 实际显示时间。
  Duration displayTime(Duration sourceTime) => Duration(
        microseconds:
            (sourceTime.inMicroseconds * rate).round() + offsetMs * 1000,
      );

  /// 把某条字幕的起点对齐到当前播放进度时，应设置的 offsetMs。
  int offsetForAnchor(Duration cueStart, Duration playerPosition) =>
      playerPosition.inMilliseconds - (cueStart.inMilliseconds * rate).round();
}

/// 字幕服务：
///  - auto 加载：DataCache(7 天) → 网络 /api/subtitles/auto（中文优先），
///    进程内再去重；失败结果只在本会话内不重试（重启 app 即重置）。
///  - 播放器设置（开关/字号/颜色）持久化到 SharedPreferences；
///    时间轴偏移/倍率按「视频 + 播放源 + 字幕」分别保存，切换即恢复。
///  - SRT 解析兼容毫秒用 ',' 或 '.' 分隔、行首缩进、CRLF。
class SubtitleService extends ChangeNotifier {
  SubtitleService._();

  static final SubtitleService instance = SubtitleService._();

  JavDBClient? _client;

  /// 绑定全局 API client（main.dart 初始化时调用）。
  static void bind(JavDBClient client) => instance._client = client;

  // —— 播放器设置（自动保存） ——

  static const _kEnabled = 'subs.enabled';
  static const _kFontSize = 'subs.font_size';
  static const _kFontColor = 'subs.font_color';
  static const _kTimings = 'subs.timing.v2';
  static const _kTimingsV1 = 'subs.timing.v1';
  static const _kIgnored = 'subs.sync.ignored.v1';
  static const _maxTimingEntries = 400;
  static const _maxIgnoredEntries = 400;
  static const _maxOffsetMs = 600000; // ±10 分钟，覆盖片头广告

  bool enabled = true;

  /// 字幕字号（逻辑像素）。
  double fontSize = 18;

  /// 字幕颜色（ARGB），默认白色。
  int fontColor = 0xFFFFFFFF;

  /// 当前上下文的时间轴修正（按视频/片源/字幕隔离）。
  SubtitleTiming _timing = SubtitleTiming.neutral;
  SubtitleTiming get timing => _timing;
  int get offsetMs => _timing.offsetMs;
  double get rate => _timing.rate;

  String? _timingKey;
  String? get currentTimingKey => _timingKey;
  TimingSource get timingSource => _timing.source;
  LoadedSubtitle? _currentSubtitle;
  LoadedSubtitle? get currentSubtitle => _currentSubtitle;

  final Map<String, SubtitleTiming> _timings = {};
  final Set<String> _ignored = {};
  bool _timingsLoaded = false;

  Future<void> loadSettings() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      enabled = prefs.getBool(_kEnabled) ?? true;
      fontSize = prefs.getDouble(_kFontSize) ?? 18;
      fontColor = prefs.getInt(_kFontColor) ?? 0xFFFFFFFF;
      final rawV2 = prefs.getString(_kTimings);
      final legacy = rawV2 == null || rawV2.isEmpty;
      final raw = legacy ? prefs.getString(_kTimingsV1) : rawV2;
      _timings
        ..clear()
        ..addAll(_decodeTimings(
          raw,
          legacySource: legacy ? TimingSource.manual : TimingSource.none,
        ));
      _ignored
        ..clear()
        ..addAll(_decodeIgnored(prefs.getString(_kIgnored)));
      _timingsLoaded = true;
      final key = _timingKey;
      if (key != null && key.isNotEmpty) {
        _timing = _timings[key] ?? SubtitleTiming.neutral;
      }
      // v1 条目迁移为 manual 后回写 v2，避免下次又走旧键。
      if (legacy && _timings.isNotEmpty) unawaited(_persistTimings());
      notifyListeners();
    } catch (_) {}
  }

  Future<void> _persistSettings() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(_kEnabled, enabled);
      await prefs.setDouble(_kFontSize, fontSize);
      await prefs.setInt(_kFontColor, fontColor);
    } catch (_) {}
  }

  static Map<String, SubtitleTiming> _decodeTimings(
    String? raw, {
    TimingSource legacySource = TimingSource.none,
  }) {
    if (raw == null || raw.isEmpty) return const {};
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! Map) return const {};
      final out = <String, SubtitleTiming>{};
      decoded.forEach((key, value) {
        if (key is! String || value is! Map) return;
        final offset = value['offset'];
        final rate = value['rate'];
        if (offset is! num || rate is! num || rate <= 0.2 || rate > 5) return;
        out[key] = SubtitleTiming(
          offsetMs: offset.round(),
          rate: rate.toDouble(),
          source: _sourceFromName(value['source']) ?? legacySource,
        );
      });
      return out;
    } catch (_) {
      return const {};
    }
  }

  static TimingSource? _sourceFromName(Object? raw) {
    switch (raw) {
      case 'server':
        return TimingSource.server;
      case 'manual':
        return TimingSource.manual;
      case 'none':
        return TimingSource.none;
      default:
        return null;
    }
  }

  static String _sourceName(TimingSource source) {
    switch (source) {
      case TimingSource.server:
        return 'server';
      case TimingSource.manual:
        return 'manual';
      case TimingSource.none:
        return 'none';
    }
  }

  static Set<String> _decodeIgnored(String? raw) {
    if (raw == null || raw.isEmpty) return const {};
    try {
      final decoded = jsonDecode(raw);
      if (decoded is! List) return const {};
      final out = <String>{};
      for (final item in decoded) {
        if (item is String && item.isNotEmpty) out.add(item);
      }
      return out;
    } catch (_) {
      return const {};
    }
  }

  Future<void> _persistTimings() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(
        _kTimings,
        jsonEncode({
          for (final e in _timings.entries)
            e.key: {
              'offset': e.value.offsetMs,
              'rate': e.value.rate,
              'source': _sourceName(e.value.source),
            },
        }),
      );
    } catch (_) {}
  }

  Future<void> _persistIgnored() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setString(_kIgnored, jsonEncode(_ignored.toList()));
    } catch (_) {}
  }

  /// 用户点「忽略」：该 key 的自动建议不再弹窗（持久化，重进页面不打扰）。
  void markSyncIgnored(String key) {
    if (key.isEmpty) return;
    _ignored.add(key);
    while (_ignored.length > _maxIgnoredEntries) {
      _ignored.remove(_ignored.first);
    }
    unawaited(_persistIgnored());
    notifyListeners();
  }

  bool unmarkSyncIgnored(String key) {
    final removed = _ignored.remove(key);
    if (removed) unawaited(_persistIgnored());
    return removed;
  }

  bool isSyncIgnored(String key) => key.isNotEmpty && _ignored.contains(key);

  /// 应用服务端自动校准结果。自动路径（[force] 为 false）只在 key 仍是
  /// 当前上下文、未被用户手动覆盖、未被忽略时生效；用户主动「应用建议」
  /// 或侧栏「重新校准」传 force=true，可覆盖 manual/ignored。
  /// 返回是否真的写入。
  bool applyServerTiming({
    required String key,
    required int offsetMs,
    required double rate,
    bool force = false,
  }) {
    if (key.isEmpty || key != _timingKey) return false;
    if (!force) {
      if (_timing.source == TimingSource.manual) return false;
      if (_ignored.contains(key)) return false;
    }
    final next = SubtitleTiming(
      offsetMs: offsetMs.clamp(-_maxOffsetMs, _maxOffsetMs),
      rate: rate.clamp(0.5, 2.0).toDouble(),
      source: TimingSource.server,
    );
    if (next.offsetMs == _timing.offsetMs &&
        (next.rate - _timing.rate).abs() < 1e-9 &&
        next.source == _timing.source) {
      return false;
    }
    _timing = next;
    if (_ignored.remove(key)) unawaited(_persistIgnored());
    _saveTiming();
    notifyListeners();
    return true;
  }

  /// 时间轴修正的存储键：视频 + 播放源/变体 + 字幕内容指纹。
  /// 同一番号换源、换字幕时会得到不同的键，避免沿用错误偏移。
  static String timingKey({
    required String code,
    required String playbackSource,
    required LoadedSubtitle? subtitle,
  }) {
    if (subtitle == null) return '';
    final cues = subtitle.cues;
    final fingerprint = [
      subtitle.source,
      subtitle.name,
      cues.length,
      cues.isEmpty ? 0 : cues.first.start.inMilliseconds,
      cues.isEmpty ? 0 : cues.last.end.inMilliseconds,
    ].join('/');
    return '$code|$playbackSource|$fingerprint';
  }

  /// 播放器在进入页面、切换片源/清晰度、字幕变化时调用。
  void bindTimelineContext({
    required String code,
    required String playbackSource,
    required LoadedSubtitle? subtitle,
  }) {
    _currentSubtitle = subtitle;
    final key = timingKey(
      code: code,
      playbackSource: playbackSource,
      subtitle: subtitle,
    );
    if (key == _timingKey) return;
    _timingKey = key;
    final next = key.isEmpty
        ? SubtitleTiming.neutral
        : (_timings[key] ?? SubtitleTiming.neutral);
    final changed = next.offsetMs != _timing.offsetMs ||
        (next.rate - _timing.rate).abs() > 1e-9 ||
        next.source != _timing.source;
    _timing = next;
    if (changed) notifyListeners();
  }

  void _saveTiming() {
    final key = _timingKey;
    if (key == null || key.isEmpty || !_timingsLoaded) return;
    _timings.remove(key);
    if (!_timing.isNeutral) _timings[key] = _timing;
    while (_timings.length > _maxTimingEntries) {
      _timings.remove(_timings.keys.first);
    }
    unawaited(_persistTimings());
  }

  void setEnabled(bool v) {
    enabled = v;
    _persistSettings();
    notifyListeners();
  }

  void setFontSize(double v) {
    fontSize = v.clamp(12, 32);
    _persistSettings();
    notifyListeners();
  }

  void setOffsetMs(int v) {
    _timing = _timing.copyWith(
      offsetMs: v.clamp(-_maxOffsetMs, _maxOffsetMs),
      source: TimingSource.manual,
    );
    _saveTiming();
    notifyListeners();
  }

  void nudgeOffset(int deltaMs) => setOffsetMs(_timing.offsetMs + deltaMs);

  void setRate(double v) {
    _timing = _timing.copyWith(
      rate: v.clamp(0.5, 2.0).toDouble(),
      source: TimingSource.manual,
    );
    _saveTiming();
    notifyListeners();
  }

  /// 用户点选「正在听到的那句」后，把它对齐到当前播放进度。
  void syncToCue(Duration cueStart, Duration playerPosition) {
    setOffsetMs(_timing.offsetForAnchor(cueStart, playerPosition));
  }

  void setFontColor(int argb) {
    fontColor = argb;
    _persistSettings();
    notifyListeners();
  }

  void resetTiming() {
    if (_timing.isNeutral && _timing.source == TimingSource.none) return;
    _timing = SubtitleTiming.neutral;
    _saveTiming();
    notifyListeners();
  }

  // —— 字幕加载 ——

  /// 会话内结果缓存 + 失败记录时间：失败结果 2 分钟内不重试，
  /// 过后自动解禁——避免偶发失败（如后端被系统冻结瞬间）锁死整个会话。
  final Map<String, LoadedSubtitle?> _mem = {};
  final Map<String, DateTime> _negAt = {};
  final Map<String, Future<LoadedSubtitle?>> _inflight = {};

  /// 预加载 / 获取字幕；确认无字幕或失败时返回 null（字幕是可选增强）。
  Future<LoadedSubtitle?> load(String code) {
    code = code.trim();
    if (code.isEmpty || _client == null) return Future.value(null);
    final f = _inflight.putIfAbsent(code, () => _loadUncached(code));
    // 完成后必须清理：否则 putIfAbsent 永远返回旧结果，
    // 负缓存过期后的重试机制被完全架空（整会话锁死“未找到”）。
    return f.whenComplete(() => _inflight.remove(code));
  }

  Future<LoadedSubtitle?> _loadUncached(String code) async {
    final hit = _mem[code];
    if (_mem.containsKey(code)) {
      if (hit != null) return hit;
      final at = _negAt[code];
      if (at != null &&
          DateTime.now().difference(at) < const Duration(minutes: 2)) {
        return null;
      }
      // 负缓存过期：重新尝试。
      _mem.remove(code);
      _negAt.remove(code);
    }

    // 持久缓存（7 天）：重进页面零请求。
    try {
      final cached = await DataCache.instance
          .read('subs.auto.v2.$code', maxAge: const Duration(days: 7));
      if (cached is Map) {
        final ls = _fromCache(code, cached.cast<String, dynamic>());
        if (ls != null) {
          _mem[code] = ls;
          notifyListeners();
          return ls;
        }
      }
    } catch (_) {}

    try {
      final ls = await _fetchAuto(code);
      if (ls != null) return ls;
      // 确定性无结果（srt/解析为空）：负缓存。
      _mem[code] = null;
      _negAt[code] = DateTime.now();
      return null;
    } catch (_) {
      // 偶发失败（后端被冻结/网络抖动）：延时自动重试一次，
      // 仍失败才负缓存（2 分钟后也可手动搜索兑底）。
      await Future<void>.delayed(const Duration(milliseconds: 1200));
      try {
        final ls = await _fetchAuto(code);
        if (ls != null) return ls;
      } catch (_) {}
      _mem[code] = null;
      _negAt[code] = DateTime.now();
      return null;
    }
  }

  /// 请求 auto 端点并应用结果（缓存/通知）；确定性空返回 null，
  /// 网络异常抛出由调用方决定重试策略。
  Future<LoadedSubtitle?> _fetchAuto(String code) async {
    final r = await _client!.autoSubtitle(code);
    final srt = r['srt'] ?? '';
    if (srt.isEmpty) return null;
    final cues = parseSrt(srt);
    if (cues.isEmpty) return null;
    final ls = LoadedSubtitle(
      code: code,
      source: r['source'] ?? '',
      lang: r['lang'] ?? '',
      name: r['name'] ?? '',
      cues: cues,
    );
    _mem[code] = ls;
    unawaited(DataCache.instance.write('subs.auto.v2.$code', {
      'source': ls.source,
      'lang': ls.lang,
      'name': ls.name,
      'srt': srt,
    }));
    notifyListeners();
    return ls;
  }

  /// 手动选择条目：下载→解析→写缓存，与 auto 结果同一存储路径，
  /// 播放器/详情页通过监听器实时收到新字幕。
  Future<LoadedSubtitle?> applyManual(
      String code, String source, String ref, String lang) async {
    if (_client == null || code.isEmpty) return null;
    try {
      final r = await _client!
          .downloadSubtitle(code: code, source: source, ref: ref, lang: lang);
      final srt = r['srt'] ?? '';
      if (srt.isEmpty) return null;
      final cues = parseSrt(srt);
      if (cues.isEmpty) return null;
      final ls = LoadedSubtitle(
        code: code,
        source: source,
        lang: r['lang'] ?? lang,
        name: r['name'] ?? '',
        cues: cues,
      );
      _mem[code] = ls;
      _negAt.remove(code);
      unawaited(DataCache.instance.write('subs.auto.v2.$code', {
        'source': ls.source,
        'lang': ls.lang,
        'name': ls.name,
        'srt': srt,
      }));
      notifyListeners();
      return ls;
    } catch (e) {
      AppLogger.warning('Manual subtitle apply failed: $e');
      return null;
    }
  }

  LoadedSubtitle? _fromCache(String code, Map<String, dynamic> box) {
    final srt = box['srt'] as String? ?? '';
    if (srt.isEmpty) return null;
    final cues = parseSrt(srt);
    if (cues.isEmpty) return null;
    return LoadedSubtitle(
      code: code,
      source: box['source'] as String? ?? '',
      lang: box['lang'] as String? ?? '',
      name: box['name'] as String? ?? '',
      cues: cues,
    );
  }

  // —— SRT 解析与查找 ——

  static final _tsRe = RegExp(
      r'(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})');

  static final _tagRe = RegExp(r'<[^>]+>');

  /// 解析 SRT。subtitlecat 的机器翻译时间戳用 '.' 分隔毫秒、行首带缩进，
  /// 标准字幕用 ','；两者都兼容。HTML 内联标签（<i> 等）剥掉。
  static List<SubCue> parseSrt(String raw) {
    final norm = raw.replaceAll('\r\n', '\n').replaceAll('\r', '\n');
    final cues = <SubCue>[];
    for (final block in norm.split('\n\n')) {
      final m = _tsRe.firstMatch(block);
      if (m == null) continue;
      final start = _duration(m[1]!, m[2]!, m[3]!, m[4]!);
      final end = _duration(m[5]!, m[6]!, m[7]!, m[8]!);
      // 文本取时间戳行之后的所有非空行；剥掉 <i>/<font> 等内联标签。
      final idx = block.indexOf(m[0]!) + m[0]!.length;
      final text = block
          .substring(idx)
          .split('\n')
          .map((l) => l.replaceAll(_tagRe, '').trim())
          .where((l) => l.isNotEmpty)
          .join('\n');
      if (text.isEmpty || end <= start) continue;
      cues.add(SubCue(start, end, text));
    }
    cues.sort((a, b) => a.start.compareTo(b.start));
    return cues;
  }

  static Duration _duration(String h, String m, String s, String ms) {
    // 毫秒段可能是 1-3 位，统一补齐到 3 位。
    final millis = int.parse(ms.padRight(3, '0'));
    return Duration(
      hours: int.parse(h),
      minutes: int.parse(m),
      seconds: int.parse(s),
      milliseconds: millis,
    );
  }

  /// 二分查找 pos 对应的 cue（不在任何 cue 时间段内返回 null）。
  static SubCue? cueAt(List<SubCue> cues, Duration pos) {
    int lo = 0, hi = cues.length - 1, ans = -1;
    while (lo <= hi) {
      final mid = (lo + hi) >> 1;
      if (cues[mid].start <= pos) {
        ans = mid;
        lo = mid + 1;
      } else {
        hi = mid - 1;
      }
    }
    if (ans < 0) return null;
    final c = cues[ans];
    return pos <= c.end ? c : null;
  }
}
