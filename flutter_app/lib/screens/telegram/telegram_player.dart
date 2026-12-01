import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';

import '../../api/client.dart';
import '../../api/models.dart';
import '../../api/telegram_models.dart';
import '../video_player_screen.dart';

/// 用后端 Range 流地址打开播放器；Web 端对 MKV/HEVC 给出提示。
void openTelegramStream(
  BuildContext context, {
  required JavDBClient client,
  required String title,
  required String streamUrl,
  String mimeType = '',
  String fileName = '',
}) {
  if (streamUrl.isEmpty) return;
  final format = telegramPlaybackFormat(mimeType, fileName);
  if (kIsWeb && format == 'mkv') {
    ScaffoldMessenger.of(context).showSnackBar(
      const SnackBar(content: Text('浏览器可能无法播放 MKV/HEVC，请使用桌面或移动端播放器')),
    );
  }
  final stream = VideoStream(
    url: client.telegramUrl(streamUrl),
    format: format,
    source: 'telegram',
    direct: true,
  );
  Navigator.push(
    context,
    MaterialPageRoute(
      builder: (_) => VideoPlayerScreen(
        streams: [stream],
        title: title,
      ),
    ),
  );
}
