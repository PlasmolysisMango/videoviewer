import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/api/asmr_models.dart';

void main() {
  test('parses feed page envelope', () {
    final page = AsmrFeedPage.fromJson(jsonDecode('''
      {
        "items": [{
          "id": 28327,
          "title": "竹叶-z 芝芝 领夹麦",
          "url": "https://www.asmr1.cc/post/",
          "slug": "post",
          "cover_url": "https://www.asmr1.cc/cover.webp",
          "published_at": "2026-12-01T09:07:45",
          "category": "助眠视频分类",
          "tags": [{"id": 495, "name": "竹叶-z", "count": 3}]
        }],
        "page": 1, "max_page": 365, "total": 7292, "has_next": true
      }
    ''') as Map<String, dynamic>);
    expect(page.total, 7292);
    expect(page.hasNext, isTrue);
    expect(page.items.single.title, '竹叶-z 芝芝 领夹麦');
    expect(page.items.single.tags.single.name, '竹叶-z');
  });

  test('parses playable article detail', () {
    final detail = AsmrArticleDetail.fromJson(jsonDecode('''
      {
        "article": {"id": 28327, "title": "t", "tags": []},
        "content_text": "",
        "streams": [{
          "url": "https://yurawzq6o26.sssrr.org/sora/304869891/token",
          "referer": "https://player.abyssplayer.com/CHEwX0Psb",
          "label": "720p", "format": "mp4", "size": 304869891, "height": 720
        }],
        "playable": true,
        "message": ""
      }
    ''') as Map<String, dynamic>);
    expect(detail.playable, isTrue);
    expect(detail.streams.single.height, 720);
    expect(detail.streams.single.referer,
        'https://player.abyssplayer.com/CHEwX0Psb');
  });

  test('parses audio article notice', () {
    final detail = AsmrArticleDetail.fromJson(jsonDecode('''
      {
        "article": {"id": 28275, "title": "audio"},
        "streams": [],
        "playable": false,
        "message": "音频类内容无内嵌播放源，需通过机器人下载收听"
      }
    ''') as Map<String, dynamic>);
    expect(detail.playable, isFalse);
    expect(detail.streams, isEmpty);
    expect(detail.message, contains('机器人'));
  });
}