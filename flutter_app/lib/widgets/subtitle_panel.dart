import 'dart:math' as math;

import 'package:flutter/material.dart';

import '../services/subtitle_service.dart';
import '../services/subtitle_sync_service.dart';
import 'subtitle_picker.dart';

/// 帧率换算预设：值为「字幕时间 → 视频时间」的倍率。
const _ratePresets = <(double, String)>[
  (1.0, '×1'),
  (1.0427, '×1.043'),
  (0.9590, '×0.959'),
];

/// 播放页字幕设置侧边栏：从画面右侧滑入的窄面板，打开时画面左侧仍可见，
/// 字号/时间轴等调整直接对照播放画面实时生效（无需预览块）。
class SubtitleSidePanel extends StatelessWidget {
  final String movieNumber;
  final String currentSubtitleLabel;
  final Duration Function()? currentPosition;
  final VoidCallback onClose;

  /// 自动校准状态由播放页持有；侧栏只展示与触发。
  final bool syncBusy;
  final String? syncIssue;
  final SubsyncResult? syncSuggestion;
  final VoidCallback? onAutoCalibrate;
  final VoidCallback? onApplySuggestion;

  const SubtitleSidePanel({
    super.key,
    required this.movieNumber,
    required this.currentSubtitleLabel,
    required this.onClose,
    this.currentPosition,
    this.syncBusy = false,
    this.syncIssue,
    this.syncSuggestion,
    this.onAutoCalibrate,
    this.onApplySuggestion,
  });

  static String _offsetLabel(int ms) {
    if (ms == 0) return '0.0s';
    final sign = ms > 0 ? '+' : '-';
    final absMs = ms.abs();
    if (absMs < 60000) {
      return '$sign${(absMs / 1000).toStringAsFixed(1)}s';
    }
    final minutes = absMs ~/ 60000;
    final seconds = (absMs % 60000) / 1000;
    return '$sign${minutes}m${seconds.toStringAsFixed(1)}s';
  }

  static String _fmt(Duration d) {
    final h = d.inHours;
    final m = d.inMinutes.remainder(60).toString().padLeft(2, '0');
    final s = d.inSeconds.remainder(60).toString().padLeft(2, '0');
    return h > 0 ? '$h:$m:$s' : '$m:$s';
  }

  @override
  Widget build(BuildContext context) {
    final svc = SubtitleService.instance;
    return Material(
      color: Theme.of(context).cardColor,
      elevation: 8,
      child: ListenableBuilder(
        listenable: svc,
        builder: (context, _) {
          final timing = svc.timing;
          final hasSubtitle = svc.currentSubtitle != null;
          return SafeArea(
            left: false,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                // —— 标题栏 ——
                Padding(
                  padding: const EdgeInsets.fromLTRB(12, 6, 4, 0),
                  child: Row(
                    children: [
                      const Icon(Icons.closed_caption, size: 18),
                      const SizedBox(width: 6),
                      const Expanded(
                        child: Text('字幕设置',
                            style: TextStyle(
                                fontSize: 14, fontWeight: FontWeight.w700)),
                      ),
                      IconButton(
                        icon: const Icon(Icons.close, size: 18),
                        tooltip: '关闭',
                        onPressed: onClose,
                      ),
                    ],
                  ),
                ),
                const Divider(height: 1),
                Expanded(
                  child: ListView(
                    padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
                    children: [
                      // —— 当前字幕 / 切换入口 ——
                      ListTile(
                        dense: true,
                        contentPadding: EdgeInsets.zero,
                        leading: const Icon(Icons.swap_horiz, size: 20),
                        title: Text(
                          '当前：$currentSubtitleLabel',
                          style: const TextStyle(fontSize: 13),
                        ),
                        subtitle: const Text('点击切换候选字幕',
                            style: TextStyle(fontSize: 11)),
                        trailing: const Icon(Icons.chevron_right, size: 18),
                        onTap: movieNumber.isEmpty
                            ? null
                            : () => showSubtitlePicker(context, movieNumber),
                      ),
                      const Divider(height: 1),
                      // —— 显示开关 ——
                      SwitchListTile(
                        dense: true,
                        contentPadding: EdgeInsets.zero,
                        secondary:
                            const Icon(Icons.visibility_outlined, size: 20),
                        title:
                            const Text('显示字幕', style: TextStyle(fontSize: 13)),
                        value: svc.enabled,
                        onChanged: svc.setEnabled,
                      ),
                      // —— 字号 ——
                      Row(
                        children: [
                          const Icon(Icons.format_size, size: 20),
                          const SizedBox(width: 12),
                          const Text('字号', style: TextStyle(fontSize: 13)),
                          Expanded(
                            child: Slider(
                              min: 12,
                              max: 32,
                              divisions: 10,
                              label: '${svc.fontSize.round()}',
                              value: svc.fontSize,
                              onChanged: svc.setFontSize,
                            ),
                          ),
                          Text('${svc.fontSize.round()}',
                              style: const TextStyle(
                                  fontSize: 12, fontWeight: FontWeight.bold)),
                        ],
                      ),
                      const Divider(height: 1),
                      // —— 时间轴偏移 ——
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 4),
                        child: Row(
                          children: [
                            const Icon(Icons.schedule, size: 20),
                            const SizedBox(width: 12),
                            const Text('时间轴', style: TextStyle(fontSize: 13)),
                            const Spacer(),
                            Flexible(
                              child: FittedBox(
                                fit: BoxFit.scaleDown,
                                alignment: Alignment.centerRight,
                                child: Text(
                                  '${_offsetLabel(timing.offsetMs)} · '
                                  '×${timing.rate.toStringAsFixed(3)}',
                                  style: const TextStyle(
                                      fontSize: 11,
                                      fontWeight: FontWeight.bold),
                                ),
                              ),
                            ),
                          ],
                        ),
                      ),
                      Text('字幕出现得比声音晚调正值，早调负值；按视频/片源/字幕分别保存',
                          style: TextStyle(
                              fontSize: 10,
                              color: Theme.of(context).hintColor)),
                      const SizedBox(height: 6),
                      Wrap(
                        spacing: 6,
                        runSpacing: 6,
                        children: [
                          _stepButton(svc, -30000, '-30s', hasSubtitle),
                          _stepButton(svc, -5000, '-5s', hasSubtitle),
                          _stepButton(svc, -500, '-0.5s', hasSubtitle),
                          _stepButton(svc, -100, '-0.1s', hasSubtitle),
                          _stepButton(svc, 100, '+0.1s', hasSubtitle),
                          _stepButton(svc, 500, '+0.5s', hasSubtitle),
                          _stepButton(svc, 5000, '+5s', hasSubtitle),
                          _stepButton(svc, 30000, '+30s', hasSubtitle),
                        ],
                      ),
                      const SizedBox(height: 8),
                      const Divider(height: 16),
                      _buildAutoSync(context, svc, hasSubtitle),
                      const SizedBox(height: 8),
                      SizedBox(
                        width: double.infinity,
                        child: OutlinedButton.icon(
                          icon: const Icon(Icons.sync, size: 16),
                          label: const Text('锚点同步：点选正在听到的台词',
                              style: TextStyle(fontSize: 11)),
                          onPressed: hasSubtitle && currentPosition != null
                              ? () => _openAnchorSheet(context)
                              : null,
                        ),
                      ),
                      const SizedBox(height: 8),
                      // —— 帧率换算 ——
                      const Row(
                        children: [
                          Icon(Icons.speed, size: 20),
                          SizedBox(width: 12),
                          Text('帧率校正', style: TextStyle(fontSize: 13)),
                        ],
                      ),
                      const SizedBox(height: 4),
                      Wrap(
                        spacing: 6,
                        runSpacing: 4,
                        children: [
                          for (final (value, label) in _ratePresets)
                            ChoiceChip(
                              label: Text(label,
                                  style: const TextStyle(fontSize: 10)),
                              visualDensity: VisualDensity.compact,
                              selected: (timing.rate - value).abs() < 0.0005,
                              onSelected: hasSubtitle
                                  ? (_) => svc.setRate(value)
                                  : null,
                            ),
                        ],
                      ),
                      const SizedBox(height: 4),
                      Text(
                        '字幕越往后越偏时：字幕 25fps → 视频 23.976 选 ×1.043；'
                        '反之选 ×0.959。',
                        style: TextStyle(
                            fontSize: 10, color: Theme.of(context).hintColor),
                      ),
                      const SizedBox(height: 4),
                      Center(
                        child: TextButton(
                          style: TextButton.styleFrom(
                              textStyle: const TextStyle(fontSize: 11)),
                          onPressed: timing.isNeutral ? null : svc.resetTiming,
                          child: const Text('重置时间轴'),
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          );
        },
      ),
    );
  }

  Widget _buildAutoSync(
      BuildContext context, SubtitleService svc, bool hasSubtitle) {
    final key = svc.currentTimingKey ?? '';
    final ignored = key.isNotEmpty && svc.isSyncIgnored(key);
    final suggestion = syncSuggestion;
    final hint = Theme.of(context).hintColor;
    IconData icon;
    String text;
    Color? color;
    if (syncBusy) {
      icon = Icons.hourglass_top;
      text = '自动校准：检测中…';
    } else if (syncIssue != null && syncIssue!.isNotEmpty) {
      icon = Icons.error_outline;
      text = '自动校准不可用：$syncIssue';
      color = Theme.of(context).colorScheme.error;
    } else if (suggestion != null && !suggestion.isNeutral) {
      final confidence = switch (suggestion.confidence) {
        'high' => '高置信度',
        'medium' => '中置信度',
        _ => '低置信度',
      };
      icon = suggestion.isHigh ? Icons.auto_fix_high : Icons.info_outline;
      text = '建议 ${_offsetLabel(suggestion.offsetMs)} · '
          '×${suggestion.rate.toStringAsFixed(3)}'
          '（$confidence，RMS ${suggestion.fitRmsMs.round()}ms'
          '${suggestion.asrVerified ? '，ASR 印证' : ''}）';
    } else if (suggestion != null) {
      icon = Icons.check_circle_outline;
      text = '自动校准完成：无需修正';
    } else if (svc.timingSource == TimingSource.server) {
      icon = Icons.auto_fix_high;
      text = '已应用自动校准 ${_offsetLabel(svc.offsetMs)} · '
          '×${svc.rate.toStringAsFixed(3)}';
    } else if (ignored) {
      icon = Icons.block;
      text = '已忽略自动校准建议';
    } else if (!hasSubtitle) {
      icon = Icons.subtitles_off_outlined;
      text = '加载字幕后可自动校准';
    } else {
      icon = Icons.auto_fix_high;
      text = '播放稳定后自动检测';
    }
    final canApply = suggestion != null &&
        !suggestion.isNeutral &&
        !suggestion.isLow &&
        svc.timingSource != TimingSource.server;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            Icon(icon, size: 18),
            const SizedBox(width: 12),
            const Text('自动校准', style: TextStyle(fontSize: 13)),
            const Spacer(),
            if (syncBusy)
              const SizedBox(
                width: 14,
                height: 14,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
          ],
        ),
        const SizedBox(height: 4),
        Text(text, style: TextStyle(fontSize: 11, color: color ?? hint)),
        const SizedBox(height: 6),
        Row(
          children: [
            Expanded(
              child: OutlinedButton(
                style: OutlinedButton.styleFrom(
                  padding: const EdgeInsets.symmetric(vertical: 6),
                  minimumSize: const Size(0, 30),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
                onPressed: hasSubtitle && !syncBusy ? onAutoCalibrate : null,
                child: const Text('自动校准', style: TextStyle(fontSize: 11)),
              ),
            ),
            if (canApply) ...[
              const SizedBox(width: 6),
              Expanded(
                child: FilledButton.tonal(
                  style: FilledButton.styleFrom(
                    padding: const EdgeInsets.symmetric(vertical: 6),
                    minimumSize: const Size(0, 30),
                    tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                  ),
                  onPressed: onApplySuggestion,
                  child: const Text('应用建议', style: TextStyle(fontSize: 11)),
                ),
              ),
            ],
          ],
        ),
      ],
    );
  }

  Widget _stepButton(
      SubtitleService svc, int deltaMs, String label, bool enabled) {
    return OutlinedButton(
      style: OutlinedButton.styleFrom(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 2),
        minimumSize: const Size(0, 30),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
      ),
      onPressed: enabled ? () => svc.nudgeOffset(deltaMs) : null,
      child: Text(label, style: const TextStyle(fontSize: 11)),
    );
  }

  Future<void> _openAnchorSheet(BuildContext context) async {
    final svc = SubtitleService.instance;
    final cues = svc.currentSubtitle?.cues;
    final posGetter = currentPosition;
    if (cues == null || cues.isEmpty || posGetter == null) return;

    final position = posGetter();
    final center = svc.timing.sourcePosition(position);
    final idx = _nearestIndex(cues, center);
    final lo = math.max(0, idx - 80);
    final hi = math.min(cues.length, idx + 81);
    final window = cues.sublist(lo, hi);

    final picked = await showModalBottomSheet<SubCue>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => _AnchorSyncSheet(position: position, cues: window),
    );
    if (picked == null || !context.mounted) return;

    svc.syncToCue(picked.start, posGetter());
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(content: Text('已按该句对齐（偏移 ${_offsetLabel(svc.offsetMs)}）')),
    );
  }

  static int _nearestIndex(List<SubCue> cues, Duration pos) {
    var lo = 0;
    var hi = cues.length - 1;
    while (lo < hi) {
      final mid = (lo + hi) >> 1;
      if (cues[mid].start < pos) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    if (lo > 0) {
      final prev = cues[lo - 1].start;
      final cur = cues[lo].start;
      if ((pos - prev).inMilliseconds.abs() <
          (cur - pos).inMilliseconds.abs()) {
        return lo - 1;
      }
    }
    return lo;
  }
}

/// 锚点选择底部弹层：列出当前播放位置附近的字幕，点选正在听到的一句。
class _AnchorSyncSheet extends StatelessWidget {
  final Duration position;
  final List<SubCue> cues;

  const _AnchorSyncSheet({required this.position, required this.cues});

  @override
  Widget build(BuildContext context) {
    final hint = Theme.of(context).hintColor;
    return SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.65,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
              child: Row(
                children: [
                  const Expanded(
                    child: Text('锚点同步',
                        style: TextStyle(
                            fontSize: 15, fontWeight: FontWeight.w700)),
                  ),
                  Text('当前 ${SubtitleSidePanel._fmt(position)}',
                      style: TextStyle(fontSize: 11, color: hint)),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: Text('建议先暂停在台词开始处，点选画面中正在说的那一句。',
                  style: TextStyle(fontSize: 11, color: hint)),
            ),
            const Divider(height: 1),
            Expanded(
              child: ListView.builder(
                itemCount: cues.length,
                itemBuilder: (context, i) {
                  final cue = cues[i];
                  return ListTile(
                    dense: true,
                    title: Text(
                      cue.text,
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(fontSize: 12),
                    ),
                    subtitle: Text(
                      '原字幕 ${SubtitleSidePanel._fmt(cue.start)}',
                      style: TextStyle(fontSize: 10, color: hint),
                    ),
                    onTap: () => Navigator.pop(context, cue),
                  );
                },
              ),
            ),
          ],
        ),
      ),
    );
  }
}
