import 'package:flutter/material.dart';

import '../services/subtitle_sync_service.dart';

/// 偏移格式化：<60s 显示 ±x.xs，否则 ±m:ss.s。
String formatSyncOffset(int ms) {
  if (ms == 0) return '0.0s';
  final sign = ms > 0 ? '+' : '-';
  final absMs = ms.abs();
  if (absMs < 60000) return '$sign${(absMs / 1000).toStringAsFixed(1)}s';
  final minutes = absMs ~/ 60000;
  final seconds = (absMs % 60000) / 1000;
  return '$sign${minutes}m${seconds.toStringAsFixed(1)}s';
}

/// 高置信度自动校准确认框。返回 true 表示应用、false 表示忽略、null 表示
/// 被系统手势关闭。[registerClose] 让调用方在播放上下文变化时主动关闭。
Future<bool?> showSyncSuggestionDialog(
  BuildContext context,
  SubsyncResult result, {
  void Function(VoidCallback close)? registerClose,
}) {
  return showDialog<bool>(
    context: context,
    builder: (dialogContext) {
      registerClose?.call(() {
        if (Navigator.of(dialogContext).canPop()) {
          Navigator.of(dialogContext).pop(false);
        }
      });
      return AlertDialog(
        title: const Text('字幕自动校准建议'),
        content: Text(
          '检测到高置信度时间轴修正：\n'
          '偏移 ${formatSyncOffset(result.offsetMs)}，'
          '倍率 ×${result.rate.toStringAsFixed(3)}。\n\n'
          '应用后可继续在字幕侧栏微调；若对白稀疏或片头广告导致判断偏差，可忽略。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(dialogContext).pop(false),
            child: const Text('忽略'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(dialogContext).pop(true),
            child: const Text('应用'),
          ),
        ],
      );
    },
  );
}
