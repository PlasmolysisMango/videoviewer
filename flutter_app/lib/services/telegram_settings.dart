import 'package:shared_preferences/shared_preferences.dart';

import '../api/client.dart';

/// 持久化 Telegram 机器人用户名（api_id/api_hash 只保存在后端本机配置）。
class TelegramSettings {
  static const _botKey = 'telegram_bot_username';

  static Future<String> loadBotUsername() async {
    final prefs = await SharedPreferences.getInstance();
    return prefs.getString(_botKey) ?? '';
  }

  /// 保存机器人用户名并同步到后端；同时返回最新状态。
  static Future<void> saveBotUsername(
      JavDBClient client, String username) async {
    final normalized = username.trim().replaceFirst(RegExp(r'^@'), '');
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_botKey, normalized);
    await client.telegramConfigure(botUsername: normalized);
  }
}
