import 'package:flutter/material.dart';

/// 播放器通用底部控制条：播放/暂停 + 进度条 + 时间 + 清晰度/倍速/全屏入口。
class PlayerControlBar extends StatelessWidget {
  final bool playing;
  final VoidCallback onPlayPause;
  final Duration position;
  final Duration duration;
  final ValueChanged<Duration> onSeekTo;
  final List<String> qualityLabels;
  final int currentQuality;
  final ValueChanged<int> onQualityChanged;
  final double rate;
  final ValueChanged<double> onRateChanged;
  final bool isFullscreen;
  final VoidCallback onToggleFullscreen;

  /// 字幕设置入口（null 则不显示按钮）；subtitleOn 控制图标态。
  final VoidCallback? onOpenSubtitleSettings;
  final bool subtitleOn;

  static const _rates = [0.5, 0.75, 1.0, 1.25, 1.5, 2.0];

  /// 低于该宽度（竖屏手机、横屏小屏）单行放不下全部按钮，固定按钮
  /// 会把 Expanded 进度条压到只剩几十像素，因此改为两行布局：进度条
  /// 独占一行，按钮另起一行。按窗口宽度而非父级约束判断，避免
  /// LayoutBuilder 在无界高度（Column/Positioned 底部）下撑满父级。
  static const _compactWidth = 680.0;

  const PlayerControlBar({
    super.key,
    required this.playing,
    required this.onPlayPause,
    required this.position,
    required this.duration,
    required this.onSeekTo,
    required this.qualityLabels,
    required this.currentQuality,
    required this.onQualityChanged,
    required this.rate,
    required this.onRateChanged,
    required this.isFullscreen,
    required this.onToggleFullscreen,
    this.onOpenSubtitleSettings,
    this.subtitleOn = false,
  });

  String _fmt(Duration d) {
    final m = d.inMinutes.remainder(60).toString().padLeft(2, '0');
    final s = d.inSeconds.remainder(60).toString().padLeft(2, '0');
    final h = d.inHours;
    return h > 0 ? '$h:$m:$s' : '$m:$s';
  }

  @override
  Widget build(BuildContext context) {
    final maxMs = duration.inMilliseconds.toDouble();
    final posMs =
        position.inMilliseconds.clamp(0, duration.inMilliseconds).toDouble();

    return Container(
      color: Colors.black54,
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      child: SafeArea(
        top: false,
        child: MediaQuery.sizeOf(context).width >= _compactWidth
            ? Row(
                children: [
                  _playPauseButton(),
                  _timeLabel(),
                  Expanded(
                    child: SizedBox(height: 48, child: _slider(maxMs, posMs)),
                  ),
                  _rateMenu(),
                  _qualityMenu(),
                  _subtitleButton(),
                  _fullscreenButton(),
                ],
              )
            : Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  SizedBox(
                    height: 36,
                    child: SliderTheme(
                      data: SliderTheme.of(context).copyWith(
                        trackHeight: 4,
                        thumbShape:
                            const RoundSliderThumbShape(enabledThumbRadius: 7),
                        overlayShape:
                            const RoundSliderOverlayShape(overlayRadius: 14),
                      ),
                      child: _slider(maxMs, posMs),
                    ),
                  ),
                  Row(
                    children: [
                      _playPauseButton(compact: true),
                      Expanded(child: _timeLabel(ellipsize: true)),
                      _rateMenu(compact: true),
                      _qualityMenu(compact: true),
                      _subtitleButton(compact: true),
                      _fullscreenButton(compact: true),
                    ],
                  ),
                ],
              ),
      ),
    );
  }

  Widget _slider(double maxMs, double posMs) {
    return Slider(
      value: maxMs > 0 ? posMs : 0,
      max: maxMs > 0 ? maxMs : 1,
      onChanged: maxMs > 0
          ? (v) => onSeekTo(Duration(milliseconds: v.round()))
          : null,
    );
  }

  Widget _playPauseButton({bool compact = false}) {
    return IconButton(
      icon: Icon(playing ? Icons.pause : Icons.play_arrow,
          color: Colors.white),
      onPressed: onPlayPause,
      visualDensity: compact ? VisualDensity.compact : null,
    );
  }

  Widget _timeLabel({bool ellipsize = false}) {
    return Text(
      '${_fmt(position)} / ${_fmt(duration)}',
      maxLines: 1,
      overflow: ellipsize ? TextOverflow.ellipsis : TextOverflow.clip,
      style: const TextStyle(color: Colors.white, fontSize: 12),
    );
  }

  Widget _rateMenu({bool compact = false}) {
    return PopupMenuButton<double>(
      tooltip: '倍速',
      initialValue: rate,
      onSelected: onRateChanged,
      itemBuilder: (_) => _rates
          .map((r) => PopupMenuItem(
                value: r,
                child: Row(
                  children: [
                    if (r == rate)
                      const Icon(Icons.check, size: 18)
                    else
                      const SizedBox(width: 18),
                    const SizedBox(width: 8),
                    Text('${r}x'),
                  ],
                ),
              ))
          .toList(),
      child: Padding(
        padding: EdgeInsets.symmetric(
            horizontal: compact ? 6 : 10, vertical: compact ? 4 : 6),
        child: Text(
          '${rate}x',
          style: const TextStyle(color: Colors.white, fontSize: 13),
        ),
      ),
    );
  }

  Widget _qualityMenu({bool compact = false}) {
    if (qualityLabels.length <= 1) {
      return const SizedBox.shrink();
    }
    return PopupMenuButton<int>(
      tooltip: '清晰度',
      initialValue: currentQuality,
      onSelected: onQualityChanged,
      itemBuilder: (_) => List.generate(qualityLabels.length, (i) {
        return PopupMenuItem(
          value: i,
          child: Row(
            children: [
              if (i == currentQuality)
                const Icon(Icons.check, size: 18)
              else
                const SizedBox(width: 18),
              const SizedBox(width: 8),
              Text(qualityLabels[i]),
            ],
          ),
        );
      }).toList(),
      child: Padding(
        padding: EdgeInsets.symmetric(
            horizontal: compact ? 6 : 10, vertical: compact ? 4 : 6),
        child: Text(
          qualityLabels[currentQuality],
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: const TextStyle(color: Colors.white, fontSize: 13),
        ),
      ),
    );
  }

  Widget _subtitleButton({bool compact = false}) {
    final open = onOpenSubtitleSettings;
    if (open == null) {
      return const SizedBox.shrink();
    }
    return IconButton(
      icon: Icon(
        subtitleOn ? Icons.closed_caption : Icons.closed_caption_off,
        color: Colors.white,
      ),
      tooltip: '字幕',
      onPressed: open,
      visualDensity: compact ? VisualDensity.compact : null,
    );
  }

  Widget _fullscreenButton({bool compact = false}) {
    return IconButton(
      icon: Icon(
        isFullscreen ? Icons.fullscreen_exit : Icons.fullscreen,
        color: Colors.white,
      ),
      tooltip: isFullscreen ? '退出全屏' : '全屏',
      onPressed: onToggleFullscreen,
      visualDensity: compact ? VisualDensity.compact : null,
    );
  }
}