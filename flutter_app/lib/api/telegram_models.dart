/// Telegram 接入（后端 /api/telegram/*）的前端模型。
class TelegramUser {
  final int id;
  final String firstName;
  final String lastName;
  final String username;

  TelegramUser({
    required this.id,
    this.firstName = '',
    this.lastName = '',
    this.username = '',
  });

  factory TelegramUser.fromJson(Map<String, dynamic> json) {
    return TelegramUser(
      id: (json['id'] as num?)?.toInt() ?? 0,
      firstName: json['first_name'] as String? ?? '',
      lastName: json['last_name'] as String? ?? '',
      username: json['username'] as String? ?? '',
    );
  }

  String get displayName {
    final name = '$firstName $lastName'.trim();
    if (name.isNotEmpty) return name;
    return username.isNotEmpty ? '@$username' : 'Telegram 用户';
  }
}

class TelegramStatus {
  final bool configured;
  final bool loggedIn;
  final bool running;
  final String stage;
  final String botUsername;
  final String error;
  final TelegramUser? user;

  TelegramStatus({
    this.configured = false,
    this.loggedIn = false,
    this.running = false,
    this.stage = '',
    this.botUsername = '',
    this.error = '',
    this.user,
  });

  factory TelegramStatus.fromJson(Map<String, dynamic> json) {
    final user = json['user'];
    return TelegramStatus(
      configured: json['configured'] as bool? ?? false,
      loggedIn: json['logged_in'] as bool? ?? false,
      running: json['running'] as bool? ?? false,
      stage: json['stage'] as String? ?? '',
      botUsername: json['bot_username'] as String? ?? '',
      error: json['error'] as String? ?? '',
      user: user is Map<String, dynamic> ? TelegramUser.fromJson(user) : null,
    );
  }
}

class TelegramChannel {
  final int id;
  final String title;
  final String username;
  final String kind;

  TelegramChannel({
    required this.id,
    required this.title,
    this.username = '',
    this.kind = '',
  });

  factory TelegramChannel.fromJson(Map<String, dynamic> json) {
    return TelegramChannel(
      id: (json['id'] as num?)?.toInt() ?? 0,
      title: json['title'] as String? ?? '',
      username: json['username'] as String? ?? '',
      kind: json['kind'] as String? ?? '',
    );
  }
}

class TelegramMedia {
  final int messageId;
  final String kind;
  final String title;
  final String fileName;
  final String mimeType;
  final int size;
  final int duration;
  final int width;
  final int height;
  final int date;
  final String caption;
  final String streamUrl;
  final String thumbUrl;

  TelegramMedia({
    required this.messageId,
    required this.kind,
    this.title = '',
    this.fileName = '',
    this.mimeType = '',
    this.size = 0,
    this.duration = 0,
    this.width = 0,
    this.height = 0,
    this.date = 0,
    this.caption = '',
    this.streamUrl = '',
    this.thumbUrl = '',
  });

  factory TelegramMedia.fromJson(Map<String, dynamic> json) {
    return TelegramMedia(
      messageId: (json['message_id'] as num?)?.toInt() ?? 0,
      kind: json['kind'] as String? ?? '',
      title: json['title'] as String? ?? '',
      fileName: json['file_name'] as String? ?? '',
      mimeType: json['mime_type'] as String? ?? '',
      size: (json['size'] as num?)?.toInt() ?? 0,
      duration: (json['duration'] as num?)?.toInt() ?? 0,
      width: (json['width'] as num?)?.toInt() ?? 0,
      height: (json['height'] as num?)?.toInt() ?? 0,
      date: (json['date'] as num?)?.toInt() ?? 0,
      caption: json['caption'] as String? ?? '',
      streamUrl: json['stream_url'] as String? ?? '',
      thumbUrl: json['thumb_url'] as String? ?? '',
    );
  }

  bool get playable => streamUrl.isNotEmpty;
}

class TelegramMediaPage {
  final List<TelegramMedia> items;
  final int nextOffsetId;

  TelegramMediaPage({required this.items, this.nextOffsetId = 0});

  factory TelegramMediaPage.fromJson(Map<String, dynamic> json) {
    final raw = json['items'];
    return TelegramMediaPage(
      items: raw is List
          ? raw
              .whereType<Map<String, dynamic>>()
              .map(TelegramMedia.fromJson)
              .toList()
          : const [],
      nextOffsetId: (json['next_offset_id'] as num?)?.toInt() ?? 0,
    );
  }
}

class TelegramSearchResult {
  final String id;
  final String kind;
  final String title;
  final String description;
  final String url;
  final String fileName;
  final String mimeType;
  final int size;
  final int duration;
  final String streamUrl;
  final String thumbUrl;

  TelegramSearchResult({
    required this.id,
    required this.kind,
    this.title = '',
    this.description = '',
    this.url = '',
    this.fileName = '',
    this.mimeType = '',
    this.size = 0,
    this.duration = 0,
    this.streamUrl = '',
    this.thumbUrl = '',
  });

  factory TelegramSearchResult.fromJson(Map<String, dynamic> json) {
    return TelegramSearchResult(
      id: json['id'] as String? ?? '',
      kind: json['kind'] as String? ?? '',
      title: json['title'] as String? ?? '',
      description: json['description'] as String? ?? '',
      url: json['url'] as String? ?? '',
      fileName: json['file_name'] as String? ?? '',
      mimeType: json['mime_type'] as String? ?? '',
      size: (json['size'] as num?)?.toInt() ?? 0,
      duration: (json['duration'] as num?)?.toInt() ?? 0,
      streamUrl: json['stream_url'] as String? ?? '',
      thumbUrl: json['thumb_url'] as String? ?? '',
    );
  }

  bool get playable => streamUrl.isNotEmpty;
}

class TelegramSearchPage {
  final List<TelegramSearchResult> results;
  final String nextOffset;

  TelegramSearchPage({required this.results, this.nextOffset = ''});

  factory TelegramSearchPage.fromJson(Map<String, dynamic> json) {
    final raw = json['results'];
    return TelegramSearchPage(
      results: raw is List
          ? raw
              .whereType<Map<String, dynamic>>()
              .map(TelegramSearchResult.fromJson)
              .toList()
          : const [],
      nextOffset: json['next_offset_id'] as String? ?? '',
    );
  }
}

/// 把后端返回的相对地址补全为可直连的本机 URL。
String telegramAbsoluteUrl(String baseUrl, String path) {
  if (path.isEmpty) return '';
  if (path.startsWith('http://') || path.startsWith('https://')) return path;
  return path.startsWith('/') ? '$baseUrl$path' : '$baseUrl/$path';
}

/// 根据 mime/文件名推断播放格式（mp4/mkv/webm）。
String telegramPlaybackFormat(String mimeType, String fileName) {
  final lower = '$mimeType $fileName'.toLowerCase();
  if (lower.contains('matroska') || lower.contains('.mkv')) return 'mkv';
  if (lower.contains('webm') || lower.contains('.webm')) return 'webm';
  return 'mp4';
}

String formatTelegramSize(int bytes) {
  if (bytes <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  var value = bytes.toDouble();
  var unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  final text = value >= 100 || unit == 0
      ? value.toStringAsFixed(0)
      : value.toStringAsFixed(1);
  return '$text ${units[unit]}';
}

String formatTelegramDuration(int seconds) {
  if (seconds <= 0) return '';
  final h = seconds ~/ 3600;
  final m = (seconds % 3600) ~/ 60;
  final s = seconds % 60;
  if (h > 0) {
    return '$h:${m.toString().padLeft(2, '0')}:${s.toString().padLeft(2, '0')}';
  }
  return '$m:${s.toString().padLeft(2, '0')}';
}
