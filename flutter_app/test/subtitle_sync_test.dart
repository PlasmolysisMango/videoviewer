import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/api/client.dart';
import 'package:javdb_app/services/subtitle_service.dart';
import 'package:javdb_app/services/subtitle_sync_service.dart';
import 'package:javdb_app/widgets/sync_suggestion_dialog.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _FakeSyncClient extends JavDBClient {
  _FakeSyncClient() : super('http://127.0.0.1:9');

  Map<String, dynamic> config = {
    'auto_sync_enabled': false,
    'prewarm_enabled': false,
    'cache_limit_mb': 512,
    'asr_enabled': false,
    'tools': {
      'alass': true,
      'ffmpeg': true,
      'ffprobe': true,
      'asr': false,
      'asr_reason': '未配置外置 whisper.cpp',
      'alass_version': 'alass 2.0.0',
    },
    'cache': {'used_bytes': 2048, 'limit_bytes': 536870912, 'entries': 2},
    'prewarm': {
      'state': 'auth_required',
      'done': 0,
      'total': 0,
      'last_error': '',
      'next_run_at': '',
    },
  };

  Object? failConfig;
  Object? failPush;
  Object? failSubmit;
  Map<String, dynamic>? submitResponse;
  Map<String, dynamic>? jobResponse;
  Map<String, dynamic>? lastSubmit;
  final List<Map<String, dynamic>> patches = [];

  @override
  Future<Map<String, dynamic>> getSubsyncConfig() async {
    if (failConfig != null) throw failConfig!;
    return Map.of(config);
  }

  @override
  Future<Map<String, dynamic>> setSubsyncConfig(
      Map<String, dynamic> patch) async {
    if (failPush != null) throw failPush!;
    patches.add(Map.of(patch));
    config = {...config, ...patch};
    return Map.of(config);
  }

  @override
  Future<Map<String, dynamic>> createSubsyncJob({
    required String code,
    required String playbackSource,
    required String subtitleSource,
    required String subtitleName,
    required String lang,
    required List<Map<String, dynamic>> cues,
  }) async {
    if (failSubmit != null) throw failSubmit!;
    lastSubmit = {
      'code': code,
      'playback_source': playbackSource,
      'source': subtitleSource,
      'name': subtitleName,
      'lang': lang,
      'cues': cues,
    };
    return submitResponse ?? {'state': 'queued', 'job_id': 'job-1'};
  }

  @override
  Future<Map<String, dynamic>> getSubsyncJob(String id) async {
    return jobResponse ?? {'state': 'running'};
  }

  @override
  Future<Map<String, dynamic>> runPrewarm() async => {'state': 'running'};
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  final svc = SubtitleSyncService.instance;

  setUp(() {
    SharedPreferences.setMockInitialValues({});
    svc.autoSync = true;
    svc.prewarm = false;
    svc.asr = false;
    svc.cacheLimitMb = 512;
    svc.backendAvailable = false;
    svc.lastError = null;
    svc.tools = const SubsyncTools();
    svc.cache = const SubsyncCacheStats();
    svc.prewarmStatus = const PrewarmStatus();
  });

  test('refreshConfig uses backend values and exposes tool/cache state',
      () async {
    final client = _FakeSyncClient();
    SubtitleSyncService.bind(client);

    expect(await svc.refreshConfig(), isTrue);
    expect(svc.backendAvailable, isTrue);
    expect(svc.autoSync, isFalse);
    expect(svc.tools.ready, isTrue);
    expect(svc.tools.alassVersion, 'alass 2.0.0');
    expect(svc.tools.asr, isFalse);
    expect(svc.cache.entries, 2);
    expect(svc.prewarmStatus.authRequired, isTrue);
  });

  test('refresh failure keeps local values and marks backend unavailable',
      () async {
    final client = _FakeSyncClient()..failConfig = Exception('连接失败');
    SubtitleSyncService.bind(client);

    expect(await svc.refreshConfig(), isFalse);
    expect(svc.backendAvailable, isFalse);
    expect(svc.lastError, contains('连接失败'));
    expect(svc.autoSync, isTrue, reason: '本地镜像不被清空');
  });

  test('setAutoSync pushes patch and re-applies backend response', () async {
    final client = _FakeSyncClient();
    SubtitleSyncService.bind(client);

    expect(await svc.setAutoSync(false), isNull);
    expect(client.patches.single, {'auto_sync_enabled': false});
    expect(svc.autoSync, isFalse);
  });

  test('failed push reverts the optimistic toggle', () async {
    final client = _FakeSyncClient()..failPush = Exception('拒绝');
    SubtitleSyncService.bind(client);

    final err = await svc.setAutoSync(false);
    expect(err, contains('拒绝'));
    expect(svc.autoSync, isTrue);
  });

  test('asr cannot be enabled when tools report it unavailable', () async {
    final client = _FakeSyncClient();
    SubtitleSyncService.bind(client);
    await svc.refreshConfig();

    final err = await svc.setAsr(true);
    expect(err, contains('whisper'));
    expect(svc.asr, isFalse);
  });

  test('cached submit sends cues and returns the server result', () async {
    final client = _FakeSyncClient()
      ..submitResponse = {
        'state': 'cached',
        'result': {
          'offset_ms': -7214,
          'rate': 1.0427,
          'rate_accepted': true,
          'confidence': 'high',
          'method': 'alass',
          'engine': 'alass+ffmpeg',
          'cue_count': 30,
          'audio_seconds': 300,
          'fit_rms_ms': 90.5,
          'timing_key': 'ABC-1|missav||/sub.srt/2/1000/3000',
          'asr_verified': true,
          'warnings': ['稀疏对白'],
        },
      };
    SubtitleSyncService.bind(client);

    final outcome = await svc.submit(
      code: 'ABC-1',
      playbackSource: 'missav|',
      subtitle: const LoadedSubtitle(
        code: 'ABC-1',
        source: '',
        lang: 'zh',
        name: 'sub.srt',
        cues: [
          SubCue(
              Duration(milliseconds: 1000), Duration(milliseconds: 2000), 'a'),
          SubCue(
              Duration(milliseconds: 2000), Duration(milliseconds: 3000), 'b'),
        ],
      ),
    );

    expect(outcome.ok, isTrue);
    expect(outcome.cached, isTrue);
    expect(outcome.result!.offsetMs, -7214);
    expect(outcome.result!.rate, closeTo(1.0427, 1e-9));
    expect(outcome.result!.actionable, isTrue);
    expect(outcome.result!.asrVerified, isTrue);
    expect(outcome.result!.warnings, ['稀疏对白']);
    expect(client.lastSubmit!['playback_source'], 'missav|');
    final cues = client.lastSubmit!['cues'] as List;
    expect(cues.first, {'start_ms': 1000, 'end_ms': 2000, 'text': 'a'});
  });

  test('submit reports backend errors instead of throwing', () async {
    final client = _FakeSyncClient()..failSubmit = Exception('boom');
    SubtitleSyncService.bind(client);
    final outcome = await svc.submit(
      code: 'ABC-1',
      playbackSource: 'missav|',
      subtitle: const LoadedSubtitle(
        code: 'ABC-1',
        source: '',
        lang: 'zh',
        name: 'sub.srt',
        cues: [
          SubCue(
              Duration(milliseconds: 1000), Duration(milliseconds: 2000), 'a'),
        ],
      ),
    );
    expect(outcome.ok, isFalse);
    expect(outcome.error, contains('boom'));
  });

  test('result actionability requires high confidence and a real change', () {
    const changed =
        SubsyncResult(offsetMs: -500, rate: 1.0, confidence: 'high');
    const negativeChanged =
        SubsyncResult(offsetMs: -100, rate: 1.0, confidence: 'high');
    const tiny = SubsyncResult(offsetMs: 5, rate: 1.0, confidence: 'high');
    const rateOnly =
        SubsyncResult(offsetMs: 0, rate: 0.95904, confidence: 'high');
    const neutral = SubsyncResult(offsetMs: 0, rate: 1.0, confidence: 'high');
    const medium =
        SubsyncResult(offsetMs: -500, rate: 1.0, confidence: 'medium');
    expect(changed.actionable, isTrue);
    expect(negativeChanged.actionable, isTrue);
    expect(rateOnly.actionable, isTrue);
    expect(tiny.actionable, isFalse);
    expect(neutral.actionable, isFalse);
    expect(medium.actionable, isFalse);
  });

  test('settings mirror persists and restores when the backend is down',
      () async {
    final client = _FakeSyncClient()..failConfig = Exception('offline');
    SubtitleSyncService.bind(client);

    expect(await svc.setPrewarm(true), isNull);
    await pumpEventQueue();
    final raw =
        (await SharedPreferences.getInstance()).getString('subs.sync.v1');
    expect(raw, isNotNull);
    expect((jsonDecode(raw!) as Map)['prewarm_enabled'], isTrue);

    svc.prewarm = false;
    await svc.load();
    await pumpEventQueue();
    expect(svc.prewarm, isTrue, reason: '后端离线时用本地镜像恢复');
    expect(svc.backendAvailable, isFalse);
    expect(svc.lastError, contains('offline'));
  });

  testWidgets('suggestion dialog returns apply, ignore, or close',
      (tester) async {
    const result =
        SubsyncResult(offsetMs: -7200, rate: 1.0, confidence: 'high');
    bool? answer;
    VoidCallback? closeHandle;
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: Builder(
          builder: (context) => TextButton(
            onPressed: () async {
              answer = await showSyncSuggestionDialog(
                context,
                result,
                registerClose: (close) => closeHandle = close,
              );
            },
            child: const Text('open'),
          ),
        ),
      ),
    ));

    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    expect(find.text('字幕自动校准建议'), findsOneWidget);
    expect(find.textContaining('-7.2s'), findsOneWidget);
    expect(find.textContaining('×1.000'), findsOneWidget);
    await tester.tap(find.text('应用'));
    await tester.pumpAndSettle();
    expect(answer, isTrue);

    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('忽略'));
    await tester.pumpAndSettle();
    expect(answer, isFalse);

    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    closeHandle!();
    await tester.pumpAndSettle();
    expect(answer, isFalse, reason: '播放上下文变化时按忽略处理');
  });
}
