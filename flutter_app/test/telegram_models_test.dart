import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/api/telegram_models.dart';

void main() {
  group('TelegramStatus', () {
    test('parses logged-in status with user', () {
      final status = TelegramStatus.fromJson({
        'configured': true,
        'logged_in': true,
        'running': true,
        'bot_username': 'jisou',
        'user': {
          'id': 123,
          'first_name': 'Alice',
          'last_name': 'T',
          'username': 'alice',
        },
      });
      expect(status.loggedIn, isTrue);
      expect(status.botUsername, 'jisou');
      expect(status.user?.id, 123);
      expect(status.user?.displayName, 'Alice T');
    });

    test('defaults when fields missing', () {
      final status = TelegramStatus.fromJson({});
      expect(status.configured, isFalse);
      expect(status.user, isNull);
      expect(status.error, isEmpty);
    });
  });

  group('TelegramMedia', () {
    test('parses media and page cursor', () {
      final page = TelegramMediaPage.fromJson({
        'items': [
          {
            'message_id': 9,
            'kind': 'video',
            'title': 'clip',
            'file_name': 'clip.mp4',
            'mime_type': 'video/mp4',
            'size': 1024,
            'duration': 65,
            'stream_url': '/api/telegram/stream/abc/clip.mp4',
            'thumb_url': '/api/telegram/thumb/abc',
          }
        ],
        'next_offset_id': 7,
      });
      expect(page.items, hasLength(1));
      expect(page.nextOffsetId, 7);
      final item = page.items.first;
      expect(item.playable, isTrue);
      expect(item.duration, 65);
      expect(item.thumbUrl, '/api/telegram/thumb/abc');
    });

    test('ignores malformed items', () {
      final page = TelegramMediaPage.fromJson({
        'items': [
          null,
          1,
          {'message_id': 1, 'kind': 'audio'}
        ],
      });
      expect(page.items, hasLength(1));
      expect(page.items.first.kind, 'audio');
      expect(page.nextOffsetId, 0);
    });
  });

  group('TelegramSearchPage', () {
    test('parses link and media results', () {
      final page = TelegramSearchPage.fromJson({
        'results': [
          {
            'id': 'r1',
            'kind': 'link',
            'title': 'article',
            'url': 'https://example.com/a',
          },
          {
            'id': 'r2',
            'kind': 'video',
            'stream_url': '/api/telegram/stream/tok/a.mp4',
            'mime_type': 'video/mp4',
          },
        ],
        'next_offset_id': 'next-token',
      });
      expect(page.results, hasLength(2));
      expect(page.results.first.playable, isFalse);
      expect(page.results.last.playable, isTrue);
      expect(page.nextOffset, 'next-token');
    });
  });

  group('TelegramLinkDetail', () {
    test('parses post with media', () {
      final detail = TelegramLinkDetail.fromJson({
        'kind': 'post',
        'url': 'https://t.me/demo/871',
        'channel': {
          'id': 2337,
          'title': 'demo',
          'username': 'demo',
          'kind': 'channel',
          'joined': false,
        },
        'post': {
          'message_id': 871,
          'date': 1733218242,
          'caption': 'hello',
          'media': {
            'message_id': 871,
            'kind': 'photo',
            'stream_url': '/api/telegram/stream/tok/a.jpg',
            'thumb_url': '/api/telegram/thumb/tok',
          },
        },
      });
      expect(detail.isPost, isTrue);
      expect(detail.channel?.username, 'demo');
      expect(detail.channel?.joined, isFalse);
      expect(detail.post?.caption, 'hello');
      expect(detail.post?.media?.playable, isTrue);
    });

    test('parses channel preview error and invite message', () {
      final detail = TelegramLinkDetail.fromJson({
        'kind': 'channel',
        'url': 'https://t.me/demo',
        'channel': {'id': 1, 'title': 'demo', 'joined': true},
        'preview_error': '需要先加入频道',
        'preview': [
          {'message_id': 2, 'kind': 'video'}
        ],
      });
      expect(detail.isChannel, isTrue);
      expect(detail.previewError, '需要先加入频道');
      expect(detail.preview, hasLength(1));

      final invite = TelegramLinkDetail.fromJson({
        'kind': 'invite',
        'url': 'https://t.me/+abc',
        'message': '请复制到 Telegram 打开',
      });
      expect(invite.isInvite, isTrue);
      expect(invite.channel, isNull);
      expect(invite.message, contains('复制'));
    });
  });

  group('subscriptions and quota', () {
    test('parses subscription list with degraded state', () {
      final result = TelegramSubscriptionsResult.fromJson({
        'subscriptions': [
          {
            'id': 42,
            'title': 'chan',
            'username': 'chan',
            'kind': 'supergroup',
            'added_at': 100,
            'joined': true,
          }
        ],
        'degraded': true,
        'error': 'offline',
      });
      expect(result.degraded, isTrue);
      expect(result.error, 'offline');
      final sub = result.subscriptions.single;
      expect(sub.id, 42);
      expect(sub.joined, isTrue);
      expect(sub.channel.subscribed, isTrue);
      expect(sub.channel.kindLabel, '超级群组');
    });

    test('parses join result and quota', () {
      final result = TelegramJoinResult.fromJson({
        'channel': {'id': 7, 'title': 'joined', 'joined': true},
        'quota': {
          'daily_limit': 10,
          'used_today': 1,
          'remaining': 9,
          'cooldown_seconds': 50,
          'can_join': false,
          'retry_after_seconds': 50,
        },
        'subscription': {'id': 7, 'title': 'joined', 'joined': true},
      });
      expect(result.channel?.joined, isTrue);
      expect(result.subscription?.id, 7);
      expect(result.quota?.cooldownSeconds, 50);
      expect(result.quota?.canJoin, isFalse);
      expect(result.subscriptionError, isEmpty);
    });

    test('structured API exception exposes rate limit', () {
      final err = TelegramApiException(
        statusCode: 429,
        code: 'join_cooldown',
        message: '至少间隔 60 秒',
        retryAfterSeconds: 50,
      );
      expect(err.isRateLimited, isTrue);
      expect(err.isJoinQuota, isTrue);
      expect(err.toString(), '至少间隔 60 秒');
    });
  });

  group('helpers', () {
    test('telegramAbsoluteUrl', () {
      expect(telegramAbsoluteUrl('http://127.0.0.1:18888', '/x'),
          'http://127.0.0.1:18888/x');
      expect(telegramAbsoluteUrl('http://127.0.0.1:18888', ''), isEmpty);
      expect(telegramAbsoluteUrl('http://127.0.0.1:18888', 'https://a/b'),
          'https://a/b');
    });

    test('telegramPlaybackFormat', () {
      expect(telegramPlaybackFormat('video/mp4', 'a.mp4'), 'mp4');
      expect(telegramPlaybackFormat('video/x-matroska', 'a.mkv'), 'mkv');
      expect(telegramPlaybackFormat('', 'a.webm'), 'webm');
      expect(telegramPlaybackFormat('audio/mpeg', 'a.mp3'), 'mp4');
    });

    test('formatTelegramSize', () {
      expect(formatTelegramSize(0), isEmpty);
      expect(formatTelegramSize(512), '512 B');
      expect(formatTelegramSize(1536), '1.5 KB');
      expect(formatTelegramSize(20 * 1024 * 1024), '20.0 MB');
    });

    test('formatTelegramDuration', () {
      expect(formatTelegramDuration(0), isEmpty);
      expect(formatTelegramDuration(65), '1:05');
      expect(formatTelegramDuration(3725), '1:02:05');
    });
  });
}
