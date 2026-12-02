import 'dart:async';
import 'dart:math';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:http/http.dart' as http;
import 'package:provider/provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/models.dart';
import '../providers/user_state_provider.dart';
import '../services/history.dart';
import '../services/logger.dart';
import '../services/player_engine.dart';
import '../services/subtitle_service.dart';
import '../services/subtitle_sync_service.dart';
import '../widgets/player_control_bar.dart';
import '../widgets/player_gestures.dart';
import '../widgets/subtitle_panel.dart';
import '../widgets/sync_suggestion_dialog.dart';

/// 播放默认设置（app 启动时预读，播放页同步读取）：
/// 默认清晰度上限（px），0 = 不限（保持排序默认）。
class PlayerDefaults {
  static int maxHeight = 0;

  static Future<void> load() async {
    try {
      final prefs = await SharedPreferences.getInstance();
      maxHeight = prefs.getInt('default_max_height') ?? 0;
    } catch (_) {}
  }
}

/// 原生端 HLS 播放器（video_player / ExoPlayer 原生支持 HLS，可带 Referer 直连）。
/// 支持清晰度切换（重初始化并保留进度）、倍速、手势（音量/亮度/进度）、横屏全屏。
class VideoPlayerScreen extends StatefulWidget {
  final List<VideoStream> streams;
  final String title;

  /// 当前片源的备用地址（同内容不同 CDN，调用方已探活）：当前片源初始化
  /// 失败时按序自动切换，成功即把该地址固化进对应片源（重试/重进沿用）。
  final List<String> fallbackUrls;

  /// 影片元信息：用于观影历史进度记录（空则不记录）。
  final String movieId;
  final String movieNumber;
  final String cover;

  const VideoPlayerScreen({
    super.key,
    required this.streams,
    required this.title,
    this.fallbackUrls = const [],
    this.movieId = '',
    this.movieNumber = '',
    this.cover = '',
  });

  @override
  State<VideoPlayerScreen> createState() => _VideoPlayerScreenState();
}

class _VideoPlayerScreenState extends State<VideoPlayerScreen> {
  late List<VideoStream> _streams;
  late final List<String> _fallbacks = List.of(widget.fallbackUrls);
  int _current = 0;
  PlayerEngine? _controller;
  Duration? _seekPending;

  bool _playing = false;
  Duration _position = Duration.zero;
  Duration _duration = Duration.zero;
  double _volume = 1.0;
  double _brightness = 1.0;
  double _rate = 1.0;
  bool _loading = true;
  String? _error;
  bool _isFullscreen = false;
  bool _controlsVisible = true; // 单击视频区切换控制 UI（AppBar/控制栏）
  bool _subtitlePanelOpen = false; // 字幕设置右侧侧边栏（画面仍可见可对照调整）

  // tick 节流：ExoPlayer/mpv 的事件频率远高于进度条需要，全页 setState
  // 过频会加重渲染压力，这里节流到 ~10Hz。
  DateTime _lastTickAt = DateTime.fromMillisecondsSinceEpoch(0);

  // 字幕：详情页/播放器都会触发加载（服务内去重），就绪后 overlay 渲染。
  LoadedSubtitle? _subtitle;

  // 自动校准：播放稳定后延迟提交一次，高置信度结果只弹确认框。
  Timer? _syncDebounce;
  final Set<String> _syncRequested = {};
  SubsyncResult? _syncSuggestion;
  String? _syncContextKey;
  bool _syncBusy = false;
  String? _syncIssue;
  VoidCallback? _closeSyncDialog;

  // 字幕渲染状态走 ValueNotifier 隔离：cue 与字号/颜色打包成 record
  // （结构相等性，值不变不通知），tick/设置变化只刷新 overlay 子树，
  // 不再全页 setState 扰动画面层。
  final ValueNotifier<({SubCue? cue, int color, double size})> _subtitleRender =
      ValueNotifier(const (cue: null, color: 0xFFFFFFFF, size: 20));

  // 画面实例代际：seek/切全屏后自增，重建 TextureLayer 强制重新取帧。
  // ExoPlayer seek 后视频轨重新输出，但长期复用的 TextureLayer 在
  // 部分设备上不重新合成（黑帧滞留、声音正常）；换 Key 重挂子树
  // 让新 TextureLayer 拿到 seek 后的帧。平时 key 不变，零重建。
  int _viewEpoch = 0;
  Timer? _nudgeDebounce;

  // seek 后播放意图守卫：个别直连 HLS（如 ASMRGay）在 seek 缓冲结束后
  // 会停在暂停态，需用户再点一次播放。seek 前正在播放时开启一个窗口，
  // 缓冲结束后若仍为暂停则补发 play；用户手动暂停/切换片源立即撤销。
  DateTime? _resumePlayUntil;
  DateTime _lastResumeAttempt = DateTime.fromMillisecondsSinceEpoch(0);
  // 显式播放/暂停或换源会作废尚未完成的 seek 回调，避免其重新开启守卫。
  int _playIntentEpoch = 0;

  void _nudgeView() {
    if (!mounted) return;
    setState(() => _viewEpoch++);
  }

  /// 连续手势 seek 防抖：滑动中频繁 seek 只在停顿后重建一次。
  void _scheduleNudge() {
    _nudgeDebounce?.cancel();
    _nudgeDebounce = Timer(const Duration(milliseconds: 300), () {
      _nudgeView();
    });
  }

  // 自动标看过：进入时缓存 provider（dispose 阶段不能再读 context）。
  UserStateProvider? _userState;

  @override
  void initState() {
    super.initState();
    _userState = context.read<UserStateProvider>();
    _streams = VideoStream.sortStreams(widget.streams);
    _current = _pickDefaultStream(_streams);
    _bindTimeline(null);
    _initController();
    SubtitleService.instance.addListener(_onSubtitleChanged);
    if (widget.movieNumber.isNotEmpty) {
      SubtitleService.instance.load(widget.movieNumber).then((ls) {
        if (mounted && ls != null) _onSubtitleChanged();
      });
    }
  }

  void _onSubtitleChanged() {
    if (!mounted || widget.movieNumber.isEmpty) return;
    // load() 命中会话缓存时同步返回；设置变化时也借此触发重建。
    SubtitleService.instance.load(widget.movieNumber).then((ls) {
      if (!mounted) return;
      final changed = !identical(_subtitle, ls);
      // 开关字幕不影响 _subtitle 实例，但控制栏图标需要跟着变。
      final wasActive = _subtitle != null && SubtitleService.instance.enabled;
      _subtitle = ls;
      _bindTimeline(ls);
      final isActive = _subtitle != null && SubtitleService.instance.enabled;
      _updateSubtitleRender(_controller?.position ?? _position);
      // 字幕源/开关变化才刷新控制栏图标与侧边栏标签；cue 与字号等
      // 细粒度更新走 _subtitleRender notifier，不全页 setState。
      if (changed || wasActive != isActive) setState(() {});
    });
  }

  /// 播放源/变体的稳定标识：同一源不同清晰度共享时间轴修正。
  String _timingPlaybackKey(VideoStream s) {
    final flags = [
      if (s.ltx == true) 'ltx',
      if (s.uncensored == true) 'uc',
      if (s.cnsub == true) 'cn',
    ].join('+');
    // 与后端 syncPlaybackSource 一致：空来源统一为 '?'。
    final source = (s.source == null || s.source!.isEmpty) ? '?' : s.source!;
    return '$source|$flags';
  }

  void _bindTimeline(LoadedSubtitle? ls) {
    SubtitleService.instance.bindTimelineContext(
      code: widget.movieNumber,
      playbackSource: _timingPlaybackKey(_streams[_current]),
      subtitle: ls,
    );
    final key = SubtitleService.instance.currentTimingKey ?? '';
    final changed = key != _syncContextKey;
    _syncContextKey = key;
    _syncDebounce?.cancel();
    if (changed) {
      _syncSuggestion = null;
      _syncIssue = null;
      _syncBusy = false;
      final close = _closeSyncDialog;
      if (close != null) {
        _closeSyncDialog = null;
        WidgetsBinding.instance.addPostFrameCallback((_) => close());
      }
    }
    _scheduleSync();
  }

  /// 播放稳定后延迟 4 秒触发一次自动校准；按当前 key 去重，
  /// 手动改过时间轴/已应用/已忽略的上下文不再自动提交。
  void _scheduleSync() {
    _syncDebounce?.cancel();
    final svc = SubtitleService.instance;
    final key = svc.currentTimingKey ?? '';
    if (key.isEmpty || _subtitle == null) return;
    final syncSvc = SubtitleSyncService.instance;
    if (!syncSvc.autoSync) return;
    // 已知后端工具缺失时不再自动提交；未知（配置尚未拉取）仍让后端判定。
    if (syncSvc.backendAvailable && !syncSvc.ready) return;
    if (svc.timingSource != TimingSource.none) return;
    if (svc.isSyncIgnored(key) || _syncRequested.contains(key)) return;
    _syncDebounce = Timer(const Duration(seconds: 4), () => _runSync(key));
  }

  Future<void> _runSync(String key, {bool force = false}) async {
    final svc = SubtitleService.instance;
    final ls = _subtitle;
    if (ls == null || key != svc.currentTimingKey) return;
    if (!force && _syncRequested.contains(key)) return;
    _syncRequested.add(key);
    if (mounted) {
      setState(() {
        _syncBusy = true;
        _syncIssue = null;
      });
    }
    final outcome = await SubtitleSyncService.instance.submit(
      code: widget.movieNumber,
      playbackSource: _timingPlaybackKey(_streams[_current]),
      subtitle: ls,
      keepPolling: () => mounted && svc.currentTimingKey == key,
    );
    if (!mounted || svc.currentTimingKey != key) return;
    final result = outcome.result;
    setState(() {
      _syncBusy = false;
      if (outcome.error != null) {
        _syncIssue = outcome.error;
      } else if (result != null) {
        _syncIssue = null;
        _syncSuggestion = result;
      }
    });
    if (result == null || !result.actionable) return;
    if (!force && svc.timingSource != TimingSource.none) return;
    await _confirmSyncSuggestion(key, result);
  }

  Future<void> _confirmSyncSuggestion(String key, SubsyncResult result) async {
    if (_closeSyncDialog != null) return;
    final svc = SubtitleService.instance;
    final apply = await showSyncSuggestionDialog(
      context,
      result,
      registerClose: (close) => _closeSyncDialog = close,
    );
    _closeSyncDialog = null;
    if (!mounted || svc.currentTimingKey != key) return;
    if (apply == true) {
      svc.applyServerTiming(
        key: key,
        offsetMs: result.offsetMs,
        rate: result.rate,
        force: true,
      );
      _syncSuggestion = null;
      _updateSubtitleRender(_controller?.position ?? _position);
    } else {
      svc.markSyncIgnored(key);
    }
    setState(() {});
  }

  /// 侧栏「自动校准」：先清除忽略标记，再强制重新检测。
  void _autoCalibrate() {
    final svc = SubtitleService.instance;
    final key = svc.currentTimingKey ?? '';
    if (key.isEmpty || _subtitle == null) return;
    svc.unmarkSyncIgnored(key);
    setState(() {
      _syncSuggestion = null;
      _syncIssue = null;
    });
    _runSync(key, force: true);
  }

  void _applySyncSuggestion() {
    final svc = SubtitleService.instance;
    final key = svc.currentTimingKey ?? '';
    final result = _syncSuggestion;
    if (key.isEmpty || result == null) return;
    svc.applyServerTiming(
      key: key,
      offsetMs: result.offsetMs,
      rate: result.rate,
      force: true,
    );
    _syncSuggestion = null;
    _updateSubtitleRender(_controller?.position ?? _position);
    setState(() {});
  }

  /// 按当前进度重算字幕渲染状态并写入 notifier；record 的结构相等性
  /// 保证 cue 与字号/颜色都未变化时零通知。
  void _updateSubtitleRender(Duration position) {
    final ls = _subtitle;
    final svc = SubtitleService.instance;
    SubCue? cue;
    if (ls != null && svc.enabled) {
      // timing 负责偏移与帧率倍率；正值偏移 = 字幕延后，等价于把进度回拨。
      cue = SubtitleService.cueAt(ls.cues, svc.timing.sourcePosition(position));
    }
    _subtitleRender.value =
        (cue: cue, color: svc.fontColor, size: svc.fontSize);
  }

  /// 默认清晰度选择：设置"不限"时返回 0（保持排序默认——变体优先、
  /// 同变体高清晰度）；设置了上限则在不超过上限的片源里取最高的，
  /// 全部超上限时取最低档（最接近上限）。
  int _pickDefaultStream(List<VideoStream> streams) {
    final maxH = PlayerDefaults.maxHeight;
    if (maxH <= 0 || streams.isEmpty) return 0;
    var best = -1, bestH = -1;
    var lowest = 0, lowestH = 1 << 30;
    for (var i = 0; i < streams.length; i++) {
      final h = streams[i].qualityHeight ?? 0;
      if (h < lowestH) {
        lowestH = h;
        lowest = i;
      }
      if (h > 0 && h <= maxH && h > bestH) {
        bestH = h;
        best = i;
      }
    }
    return best >= 0 ? best : lowest;
  }

  Future<void> _initController() async {
    _cancelResumeAfterSeek();
    setState(() {
      _loading = true;
      _error = null;
    });
    final old = _controller;
    _controller = null;

    final stream = _streams[_current];
    final headers = <String, String>{};
    if (stream.referer != null && stream.referer!.isNotEmpty) {
      headers['Referer'] = stream.referer!;
    }

    try {
      AppLogger.info('Initializing video: ${stream.url}');
      final c = await createPlayerEngine(url: stream.url, headers: headers);
      if (!mounted) {
        await c.dispose();
        await old?.dispose();
        return;
      }
      _controller = c;
      c.onTick = _onPlayerTick;
      await old?.dispose();
      await c.setVolume(_volume);
      await c.setRate(_rate);
      setState(() => _loading = false);
      final seek = _seekPending;
      if (seek != null) {
        await c.seek(seek);
        _seekPending = null;
      }
      await c.play();
      _scheduleSync();
    } catch (e) {
      AppLogger.error('Failed to initialize video', e);
      await old?.dispose();
      await _handleInitFailure(stream, e);
    }
  }

  /// 初始化失败：还有备用源则消费一条重试（备用地址固化进当前片源并提示），
  /// 否则展示错误（本机 HLS 中继地址附自检信息）。备用源数量有界（后端单次
  /// 探测上限 4 条），递归深度不会失控。
  Future<void> _handleInitFailure(VideoStream failed, Object error) async {
    String? next;
    while (_fallbacks.isNotEmpty) {
      final candidate = _fallbacks.removeAt(0);
      if (candidate != failed.url) {
        next = candidate;
        break;
      }
    }
    if (next == null) {
      final detail = await _diagnoseProxyFailure(failed.url);
      if (mounted) {
        setState(() {
          _error = detail == null
              ? error.toString()
              : '${error.toString()}\n$detail';
          _loading = false;
        });
      }
      return;
    }
    AppLogger.info('Switching to fallback stream');
    _streams[_current] = _withUrl(failed, next);
    if (!mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(content: Text('当前源不可用，已切换备用源')),
    );
    await _initController();
  }

  /// 复制片源并替换播放地址（备用源与原片源同内容，仅 CDN 地址不同）。
  VideoStream _withUrl(VideoStream s, String url) => VideoStream(
        url: url,
        referer: s.referer,
        resolution: s.resolution,
        qualityHeight: s.qualityHeight,
        bandwidth: s.bandwidth,
        source: s.source,
        uncensored: s.uncensored,
        cnsub: s.cnsub,
        ltx: s.ltx,
        format: s.format,
        direct: s.direct,
      );

  /// 初始化失败时对播放地址做一次自检重取（仅本机 HLS 中继地址）：ExoPlayer
  /// 只给 "Source error"，无法区分上游取流失败与其它原因；把自检得到的 HTTP
  /// 状态与正文前缀（折叠查询串脱敏）拼进错误文案，便于在手机上定位断点。
  Future<String?> _diagnoseProxyFailure(String url) async {
    if (!url.contains('/api/hls/')) return null;
    try {
      final resp =
          await http.get(Uri.parse(url)).timeout(const Duration(seconds: 8));
      var head = resp.body;
      if (head.length > 120) head = head.substring(0, 120);
      head = head.replaceAll(RegExp(r'\?[^ "\r\n]*'), r'?…').trim();
      return '自检 HTTP ${resp.statusCode} ${head.isEmpty ? '(空正文)' : head}';
    } catch (err) {
      return '自检失败: $err';
    }
  }

  void _armResumeAfterSeek(bool wasPlaying) {
    if (!wasPlaying) return;
    _resumePlayUntil = DateTime.now().add(const Duration(seconds: 20));
  }

  void _cancelResumeAfterSeek() {
    _resumePlayUntil = null;
    _playIntentEpoch++;
  }

  /// seek 后缓冲结束仍暂停时补发一次 play（最多每秒一次）。
  /// 缓冲期间持续续期，避免慢速源在加载完成前窗口先过期。
  void _maybeResumeAfterSeek(PlayerEngine c) {
    final until = _resumePlayUntil;
    if (until == null) return;
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    if (!mounted ||
        (lifecycle != null && lifecycle != AppLifecycleState.resumed) ||
        _atPlaybackEnd(c)) {
      _resumePlayUntil = null;
      return;
    }
    if (c.isBuffering) {
      _resumePlayUntil = DateTime.now().add(const Duration(seconds: 20));
      return;
    }
    if (c.isPlaying) return;
    final now = DateTime.now();
    if (now.isAfter(until)) {
      _resumePlayUntil = null;
      return;
    }
    if (now.difference(_lastResumeAttempt) < const Duration(seconds: 1)) {
      return;
    }
    _lastResumeAttempt = now;
    unawaited(c.play());
  }

  bool _atPlaybackEnd(PlayerEngine c) {
    final d = c.duration;
    return d > Duration.zero && c.position >= d - const Duration(seconds: 1);
  }

  void _onPlayerTick() {
    final e = _controller;
    if (e == null || !mounted) return;
    // 守卫放在节流之前：缓冲结束事件可能恰好落在节流窗口内，
    // 若被丢弃，暂停状态下不会再有后续 tick 触发恢复。
    _maybeResumeAfterSeek(e);
    // 节流到 ~10Hz：进度条足够平滑，避免高频全页重建。
    final now = DateTime.now();
    if (now.difference(_lastTickAt) < const Duration(milliseconds: 100)) {
      return;
    }
    _lastTickAt = now;
    // 字幕渲染状态走 notifier 增量更新，不进 setState。
    _updateSubtitleRender(e.position);
    // 稳态播放不再主动重建画面层：新版 video_player_android（SurfaceProducer
    // 纹理管线）下，稳态期反复卸载/重挂 Texture 会让新纹理与 surface 重新
    // 握手，某次握手后拿不到后续帧即永久黑屏（音频照常）。纹理重建只保留
    // seek/切全屏等离散操作触发（见 _nudgeView 调用点）。
    setState(() {
      _position = e.position;
      _duration = e.duration;
      _playing = e.isPlaying;
    });
  }

  @override
  void dispose() {
    _nudgeDebounce?.cancel();
    _syncDebounce?.cancel();
    // 观影历史：记录本次播放进度（秒），超过阈值标记为"看过"。
    if (widget.movieId.isNotEmpty) {
      HistoryService.recordProgress(
        id: widget.movieId,
        number: widget.movieNumber,
        title: widget.title,
        cover: widget.cover,
        seconds: _controller?.position.inSeconds ?? 0,
      );
    }
    // 设置开启时，播完（进度 ≥90%）自动加入 JavDB "看过"。
    // controller 即将销毁，先同步取出进度再异步判断。
    if (widget.movieId.isNotEmpty && _userState != null) {
      _autoMarkWatched(
        posSeconds: _controller?.position.inSeconds ?? 0,
        durSeconds: _controller?.duration.inSeconds ?? 0,
      );
    }
    // 退出时恢复竖屏允许 + 显示状态栏
    SystemChrome.setPreferredOrientations([
      DeviceOrientation.portraitUp,
      DeviceOrientation.landscapeLeft,
      DeviceOrientation.landscapeRight,
    ]);
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    _controller?.onTick = null;
    _controller?.dispose();
    _subtitleRender.dispose();
    SubtitleService.instance.removeListener(_onSubtitleChanged);
    super.dispose();
  }

  /// 播放结束后自动加入"看过"（设置页开关控制；进度不足 90% 不标记）。
  Future<void> _autoMarkWatched(
      {required int posSeconds, required int durSeconds}) async {
    try {
      final prefs = await SharedPreferences.getInstance();
      if (!(prefs.getBool('auto_mark_watched') ?? false)) return;
      if (durSeconds <= 0 || posSeconds < durSeconds * 0.9) return;
      await _userState!.markWatchedQuietly({
        'id': widget.movieId,
        'number': widget.movieNumber,
        'title': widget.title,
        'cover_url': widget.cover,
      });
    } catch (e) {
      AppLogger.warning('Auto mark watched failed: $e');
    }
  }

  // —— 控制动作 ——

  void _switchQuality(int idx) {
    if (idx == _current || idx < 0 || idx >= _streams.length) return;
    _seekPending = _controller?.position;
    setState(() => _current = idx);
    _bindTimeline(_subtitle);
    _initController();
  }

  void _togglePlay() {
    final c = _controller;
    if (c == null) return;
    // 用户显式操作优先于 seek 后的自动恢复。
    _cancelResumeAfterSeek();
    c.isPlaying ? c.pause() : c.play();
  }

  void _toggleControls() => setState(() {
        _controlsVisible = !_controlsVisible;
        // 收起控制栏时同步收起字幕侧边栏
        if (!_controlsVisible) _subtitlePanelOpen = false;
      });

  void _seekRelative(double seconds) {
    final c = _controller;
    if (c == null) return;
    final target =
        c.position + Duration(milliseconds: (seconds * 1000).round());
    final clamped = Duration(
      milliseconds: target.inMilliseconds.clamp(0, c.duration.inMilliseconds),
    );
    final wasPlaying = c.isPlaying;
    final epoch = _playIntentEpoch;
    unawaited(c.seek(clamped).then((_) {
      if (mounted && _controller == c && epoch == _playIntentEpoch) {
        _armResumeAfterSeek(wasPlaying);
      }
    }));
    _scheduleNudge();
  }

  Future<void> _seekTo(Duration d) async {
    final c = _controller;
    if (c == null) return;
    final wasPlaying = c.isPlaying;
    final epoch = _playIntentEpoch;
    await c.seek(d);
    if (mounted && _controller == c && epoch == _playIntentEpoch) {
      _armResumeAfterSeek(wasPlaying);
    }
    // 字幕 cue 立即对齐跳转后的位置，不等下一个 tick。
    _updateSubtitleRender(d);
    // 点击进度条跳转后立即重建画面层（见 _viewEpoch 注释）。
    _nudgeView();
  }

  void _setRate(double r) {
    setState(() => _rate = r);
    _controller?.setRate(r);
  }

  void _setVolume(double v) {
    setState(() => _volume = v);
    _controller?.setVolume(v);
  }

  /// 字幕设置：播放画面右侧滑入侧边栏，左侧画面仍可见，调整实时对照。
  void _toggleSubtitlePanel() {
    setState(() => _subtitlePanelOpen = !_subtitlePanelOpen);
  }

  /// 字幕侧边栏（两个布局分支共用）：关闭时滑出屏幕右侧。
  Widget _buildSubtitleSidePanel() {
    return AnimatedPositioned(
      duration: const Duration(milliseconds: 220),
      curve: Curves.easeOutCubic,
      right: _subtitlePanelOpen ? 0 : -270,
      top: 0,
      bottom: 0,
      width: 260,
      child: SubtitleSidePanel(
        movieNumber: widget.movieNumber,
        currentSubtitleLabel: _subtitle == null
            ? '未加载'
            : '${_subtitle!.langLabel} · ${_subtitle!.source}',
        currentPosition: () => _controller?.position ?? _position,
        syncBusy: _syncBusy,
        syncIssue: _syncIssue,
        syncSuggestion: _syncSuggestion,
        onAutoCalibrate: _subtitle == null ? null : _autoCalibrate,
        onApplySuggestion:
            _syncSuggestion == null ? null : _applySyncSuggestion,
        onClose: () => setState(() => _subtitlePanelOpen = false),
      ),
    );
  }

  /// 字幕 overlay：白字黑边（无背景色）。Positioned 恒定在 Stack 直接
  /// 层（ParentData 要求 Positioned 必须是 Stack 直接子节点），内容由
  /// ValueListenableBuilder 隔离重建，无字幕时内容为空——widget 类型
  /// 不切换，Stack 子节点结构稳定。全屏时避让浮层控制栏，控制栏隐藏
  /// 后下移贴底。
  Widget _buildSubtitleOverlay() {
    return Positioned(
      left: 24,
      right: 24,
      bottom: _isFullscreen ? (_controlsVisible ? 76 : 24) : 10,
      child: ValueListenableBuilder<({SubCue? cue, int color, double size})>(
        valueListenable: _subtitleRender,
        builder: (context, r, _) {
          final cue = r.cue;
          if (cue == null) return const SizedBox.shrink();
          return IgnorePointer(
            child: Center(
              child: Container(
                padding:
                    const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
                child: Text(
                  cue.text,
                  textAlign: TextAlign.center,
                  style: TextStyle(
                    color: Color(r.color),
                    fontSize: r.size,
                    height: 1.35,
                    shadows: const [
                      Shadow(offset: Offset(1, 1), blurRadius: 2),
                      Shadow(offset: Offset(-1, 1), blurRadius: 2),
                    ],
                  ),
                ),
              ),
            ),
          );
        },
      ),
    );
  }

  /// 切换全屏：横屏全屏 + 隐藏状态栏。
  /// 旋转导致 Flutter surface 尺寸交换；暂停-恢复促使 ExoPlayer 立即
  /// 重新输出一帧，避免旋转后 Texture 层停留黑帧。
  /// 画面 widget 的父链在普通/全屏两分支同构（见 _buildVideoArea），
  /// 同一实例被直接复用而非重建——reparent/unmount 也是黑帧来源。
  void _toggleFullscreen() {
    setState(() {
      _isFullscreen = !_isFullscreen;
      // 切换全屏时确保控制 UI 可见，方便用户退出全屏
      _controlsVisible = true;
    });
    final c = _controller;
    if (c != null && c.isPlaying) {
      unawaited(c.pause().then((_) => c.play()));
    }
    // 旋转重排同样可能让 TextureLayer 停留黑帧，换 Key 重建画面层。
    _nudgeView();
    if (_isFullscreen) {
      SystemChrome.setPreferredOrientations([
        DeviceOrientation.landscapeLeft,
        DeviceOrientation.landscapeRight,
      ]);
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    } else {
      SystemChrome.setPreferredOrientations([
        DeviceOrientation.portraitUp,
        DeviceOrientation.landscapeLeft,
        DeviceOrientation.landscapeRight,
      ]);
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = _controller;
    final initialized = c != null && c.initialized && _error == null;

    // 全屏模式：无 AppBar，视频填满屏幕，控制栏浮层
    if (_isFullscreen) {
      return Scaffold(
        backgroundColor: Colors.black,
        body: Stack(
          children: [
            _buildVideoArea(c, initialized),
            // 亮度遮罩
            Positioned.fill(
              child: IgnorePointer(
                child: Container(
                  color: Colors.black
                      .withOpacity((1 - _brightness).clamp(0.0, 0.9)),
                ),
              ),
            ),
            _buildSubtitleOverlay(),
            // 手势层
            Positioned.fill(
              child: PlayerGestureOverlay(
                playing: _playing,
                onSingleTap: _toggleControls,
                onDoubleTap: _togglePlay,
                volume: _volume,
                brightness: _brightness,
                onVolumeChanged: _setVolume,
                onBrightnessChanged: (v) => setState(() => _brightness = v),
                onSeek: _seekRelative,
                child: const SizedBox.expand(),
              ),
            ),
            // 底部控制栏（浮层）
            if (_controlsVisible)
              Positioned(
                left: 0,
                right: 0,
                bottom: 0,
                child: PlayerControlBar(
                  playing: _playing,
                  onPlayPause: _togglePlay,
                  position: _position,
                  duration: _duration,
                  onSeekTo: _seekTo,
                  qualityLabels: _streams.map((s) => s.label).toList(),
                  currentQuality: _current,
                  onQualityChanged: _switchQuality,
                  rate: _rate,
                  onRateChanged: _setRate,
                  isFullscreen: _isFullscreen,
                  onToggleFullscreen: _toggleFullscreen,
                  onOpenSubtitleSettings: _toggleSubtitlePanel,
                  subtitleOn:
                      _subtitle != null && SubtitleService.instance.enabled,
                ),
              ),
            // 字幕设置侧边栏（关闭时滑出屏幕右侧）
            _buildSubtitleSidePanel(),
          ],
        ),
      );
    }

    // 普通模式：AppBar + 视频 + 底部控制栏
    return Scaffold(
      backgroundColor: Colors.black,
      // 黑色背景必须显式白色前景，否则默认 onSurface 深色图标/标题看不清
      appBar: _controlsVisible
          ? AppBar(
              title: Text(widget.title, style: const TextStyle(fontSize: 16)),
              backgroundColor: Colors.black,
              foregroundColor: Colors.white,
            )
          : null,
      body: Column(
        children: [
          Expanded(
            child: Stack(
              alignment: Alignment.center,
              children: [
                _buildVideoArea(c, initialized),
                if (_loading && !initialized)
                  const CircularProgressIndicator()
                else if (_error != null)
                  _buildErrorView(),
                // 亮度遮罩
                Positioned.fill(
                  child: IgnorePointer(
                    child: Container(
                      color: Colors.black
                          .withOpacity((1 - _brightness).clamp(0.0, 0.9)),
                    ),
                  ),
                ),
                _buildSubtitleOverlay(),
                // 手势层
                Positioned.fill(
                  child: PlayerGestureOverlay(
                    playing: _playing,
                    onSingleTap: _toggleControls,
                    onDoubleTap: _togglePlay,
                    volume: _volume,
                    brightness: _brightness,
                    onVolumeChanged: _setVolume,
                    onBrightnessChanged: (v) => setState(() => _brightness = v),
                    onSeek: _seekRelative,
                    child: const SizedBox.expand(),
                  ),
                ),
                // 字幕设置侧边栏（关闭时滑出屏幕右侧）
                _buildSubtitleSidePanel(),
              ],
            ),
          ),
          if (_controlsVisible)
            PlayerControlBar(
              playing: _playing,
              onPlayPause: _togglePlay,
              position: _position,
              duration: _duration,
              onSeekTo: _seekTo,
              qualityLabels: _streams.map((s) => s.label).toList(),
              currentQuality: _current,
              onQualityChanged: _switchQuality,
              rate: _rate,
              onRateChanged: _setRate,
              isFullscreen: _isFullscreen,
              onToggleFullscreen: _toggleFullscreen,
              onOpenSubtitleSettings: _toggleSubtitlePanel,
              subtitleOn: _subtitle != null && SubtitleService.instance.enabled,
            ),
        ],
      ),
    );
  }

  /// 视频画面区：普通/全屏共用同一棵 widget 结构（Positioned.fill >
  /// ClipRect > OverflowBox > 画面实例），尺寸统一按 contain 计算（完整
  /// 显示、不变形，黑边填充剩余区域）——画面 widget 的布局尺寸始终
  /// 等于实际显示尺寸，不用 FittedBox/Transform 对 Texture 层做 GPU
  /// 缩放（部分设备旋转后黑屏）；各层 slot 同构让切全屏时同一实例
  /// 直接复用（reparent/unmount 同样是黑帧来源）。
  Widget _buildVideoArea(PlayerEngine? c, bool initialized) {
    if (!initialized || c == null) {
      return const Positioned.fill(child: SizedBox.shrink());
    }
    return Positioned.fill(
      // 隔离画面层与 UI 层的重绘：字幕/控制栏刷新不再波及 Texture 区域，
      // 画面帧更新只由 surface 通知与 _viewEpoch 确定性重建驱动。
      // 已真机验证：配合字幕 ValueNotifier 隔离彻底解决稳态/seek 黑屏。
      child: RepaintBoundary(
        child: LayoutBuilder(builder: (context, box) {
          final maxW = box.maxWidth;
          final maxH = box.maxHeight;
          final ar = c.aspectRatio; // 宽/高，未知时引擎默认 16/9
          double w, h;
          if (!maxW.isFinite || !maxH.isFinite || ar <= 0) {
            w = maxW.isFinite ? maxW : 16;
            h = maxH.isFinite ? maxH : 9;
          } else {
            // contain（普通/全屏一致）：在可用区域内最大化且完整显示，
            // 不裁切不拉伸；全屏之前用 cover 铺满会截掉画面两侧/上下。
            w = min(maxW, maxH * ar);
            h = w / ar;
          }
          return ClipRect(
            child: OverflowBox(
              alignment: Alignment.center,
              minWidth: w,
              maxWidth: w,
              minHeight: h,
              maxHeight: h,
              child: KeyedSubtree(
                key: ValueKey('view$_viewEpoch'),
                child: c.buildView(),
              ),
            ),
          );
        }),
      ),
    );
  }

  Widget _buildErrorView() {
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        const Icon(Icons.error_outline, size: 64, color: Colors.red),
        const SizedBox(height: 16),
        Text('视频加载失败: $_error'),
        const SizedBox(height: 16),
        ElevatedButton(
          onPressed: _initController,
          child: const Text('重试'),
        ),
      ],
    );
  }
}
