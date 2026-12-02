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
  final bool joined;
  final bool subscribed;
  final int participants;
  final int addedAt;

  TelegramChannel({
    required this.id,
    required this.title,
    this.username = '',
    this.kind = '',
    this.joined = false,
    this.subscribed = false,
    this.participants = 0,
    this.addedAt = 0,
  });

  factory TelegramChannel.fromJson(Map<String, dynamic> json) {
    return TelegramChannel(
      id: (json['id'] as num?)?.toInt() ?? 0,
      title: json['title'] as String? ?? '',
      username: json['username'] as String? ?? '',
      kind: json['kind'] as String? ?? '',
      joined: json['joined'] as bool? ?? false,
      subscribed: json['subscribed'] as bool? ?? false,
      participants: (json['participants'] as num?)?.toInt() ?? 0,
      addedAt: (json['added_at'] as num?)?.toInt() ?? 0,
    );
  }

  String get displayName => title.isNotEmpty ? title : '#$id';

  String get kindLabel => switch (kind) {
        'supergroup' => '超级群组',
        'group' => '群组',
        'channel' => '频道',
        _ => kind,
      };

  TelegramChannelInfo get info => TelegramChannelInfo(
        id: id,
        title: title,
        username: username,
        kind: kind,
        joined: joined,
        participants: participants,
      );
}

/// 频道详情（链接解析与加入接口返回）。
class TelegramChannelInfo {
  final int id;
  final String title;
  final String username;
  final String kind;
  final bool joined;
  final int participants;

  TelegramChannelInfo({
    required this.id,
    required this.title,
    this.username = '',
    this.kind = '',
    this.joined = false,
    this.participants = 0,
  });

  factory TelegramChannelInfo.fromJson(Map<String, dynamic> json) {
    return TelegramChannelInfo(
      id: (json['id'] as num?)?.toInt() ?? 0,
      title: json['title'] as String? ?? '',
      username: json['username'] as String? ?? '',
      kind: json['kind'] as String? ?? '',
      joined: json['joined'] as bool? ?? false,
      participants: (json['participants'] as num?)?.toInt() ?? 0,
    );
  }

  String get displayName => title.isNotEmpty ? title : '#$id';

  String get kindLabel => switch (kind) {
        'supergroup' => '超级群组',
        'group' => '群组',
        'channel' => '频道',
        _ => kind,
      };
}

class TelegramPostDetail {
  final int messageId;
  final int date;
  final String caption;
  final TelegramMedia? media;

  TelegramPostDetail({
    required this.messageId,
    this.date = 0,
    this.caption = '',
    this.media,
  });

  factory TelegramPostDetail.fromJson(Map<String, dynamic> json) {
    final media = json['media'];
    return TelegramPostDetail(
      messageId: (json['message_id'] as num?)?.toInt() ?? 0,
      date: (json['date'] as num?)?.toInt() ?? 0,
      caption: json['caption'] as String? ?? '',
      media:
          media is Map<String, dynamic> ? TelegramMedia.fromJson(media) : null,
    );
  }
}

/// `/api/telegram/link` 的解析结果。
class TelegramLinkDetail {
  final String kind;
  final String url;
  final TelegramChannelInfo? channel;
  final TelegramPostDetail? post;
  final List<TelegramMedia> preview;
  final String previewError;
  final String message;

  TelegramLinkDetail({
    required this.kind,
    required this.url,
    this.channel,
    this.post,
    this.preview = const [],
    this.previewError = '',
    this.message = '',
  });

  factory TelegramLinkDetail.fromJson(Map<String, dynamic> json) {
    final channel = json['channel'];
    final post = json['post'];
    final raw = json['preview'];
    return TelegramLinkDetail(
      kind: json['kind'] as String? ?? '',
      url: json['url'] as String? ?? '',
      channel: channel is Map<String, dynamic>
          ? TelegramChannelInfo.fromJson(channel)
          : null,
      post: post is Map<String, dynamic>
          ? TelegramPostDetail.fromJson(post)
          : null,
      preview: raw is List
          ? raw
              .whereType<Map<String, dynamic>>()
              .map(TelegramMedia.fromJson)
              .toList()
          : const [],
      previewError: json['preview_error'] as String? ?? '',
      message: json['message'] as String? ?? '',
    );
  }

  bool get isPost => kind == 'post';
  bool get isChannel => kind == 'channel';
  bool get isInvite => kind == 'invite';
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

/// 本地订阅；joined 是后端与当前 dialogs 合并后的瞬时状态。
class TelegramSubscription {
  final int id;
  final String username;
  final String title;
  final String kind;
  final int addedAt;
  final bool joined;

  TelegramSubscription({
    required this.id,
    this.username = '',
    this.title = '',
    this.kind = '',
    this.addedAt = 0,
    this.joined = false,
  });

  factory TelegramSubscription.fromJson(Map<String, dynamic> json) {
    return TelegramSubscription(
      id: (json['id'] as num?)?.toInt() ?? 0,
      username: json['username'] as String? ?? '',
      title: json['title'] as String? ?? '',
      kind: json['kind'] as String? ?? '',
      addedAt: (json['added_at'] as num?)?.toInt() ?? 0,
      joined: json['joined'] as bool? ?? false,
    );
  }

  TelegramChannel get channel => TelegramChannel(
        id: id,
        title: title,
        username: username,
        kind: kind,
        joined: joined,
        subscribed: true,
        addedAt: addedAt,
      );
}

class TelegramSubscriptionsResult {
  final List<TelegramSubscription> subscriptions;
  final bool degraded;
  final String error;

  TelegramSubscriptionsResult({
    this.subscriptions = const [],
    this.degraded = false,
    this.error = '',
  });

  factory TelegramSubscriptionsResult.fromJson(Map<String, dynamic> json) {
    final raw = json['subscriptions'];
    return TelegramSubscriptionsResult(
      subscriptions: raw is List
          ? raw
              .whereType<Map<String, dynamic>>()
              .map(TelegramSubscription.fromJson)
              .toList()
          : const [],
      degraded: json['degraded'] as bool? ?? false,
      error: json['error'] as String? ?? '',
    );
  }
}

class TelegramJoinQuota {
  final int dailyLimit;
  final int usedToday;
  final int remaining;
  final int cooldownSeconds;
  final int floodWaitSeconds;
  final bool canJoin;
  final int retryAfterSeconds;
  final bool busy;

  TelegramJoinQuota({
    this.dailyLimit = 0,
    this.usedToday = 0,
    this.remaining = 0,
    this.cooldownSeconds = 0,
    this.floodWaitSeconds = 0,
    this.canJoin = false,
    this.retryAfterSeconds = 0,
    this.busy = false,
  });

  factory TelegramJoinQuota.fromJson(Map<String, dynamic> json) {
    return TelegramJoinQuota(
      dailyLimit: (json['daily_limit'] as num?)?.toInt() ?? 0,
      usedToday: (json['used_today'] as num?)?.toInt() ?? 0,
      remaining: (json['remaining'] as num?)?.toInt() ?? 0,
      cooldownSeconds: (json['cooldown_seconds'] as num?)?.toInt() ?? 0,
      floodWaitSeconds: (json['flood_wait_seconds'] as num?)?.toInt() ?? 0,
      canJoin: json['can_join'] as bool? ?? false,
      retryAfterSeconds: (json['retry_after_seconds'] as num?)?.toInt() ?? 0,
      busy: json['busy'] as bool? ?? false,
    );
  }
}

class TelegramJoinResult {
  final TelegramChannelInfo? channel;
  final TelegramJoinQuota? quota;
  final TelegramSubscription? subscription;
  final String subscriptionError;

  TelegramJoinResult({
    this.channel,
    this.quota,
    this.subscription,
    this.subscriptionError = '',
  });

  factory TelegramJoinResult.fromJson(Map<String, dynamic> json) {
    final channel = json['channel'];
    final quota = json['quota'];
    final sub = json['subscription'];
    return TelegramJoinResult(
      channel: channel is Map<String, dynamic>
          ? TelegramChannelInfo.fromJson(channel)
          : null,
      quota: quota is Map<String, dynamic>
          ? TelegramJoinQuota.fromJson(quota)
          : null,
      subscription: sub is Map<String, dynamic>
          ? TelegramSubscription.fromJson(sub)
          : null,
      subscriptionError: json['subscription_error'] as String? ?? '',
    );
  }
}

/// 后端 Telegram 接口的结构化错误；限流时带 code 与剩余秒数。
class TelegramApiException implements Exception {
  final int statusCode;
  final String code;
  final String message;
  final int retryAfterSeconds;

  TelegramApiException({
    required this.statusCode,
    this.code = '',
    this.message = 'Request failed',
    this.retryAfterSeconds = 0,
  });

  bool get isRateLimited => statusCode == 429;

  bool get isJoinQuota => code.startsWith('join_') || code == 'flood_wait';

  @override
  String toString() => message;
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
