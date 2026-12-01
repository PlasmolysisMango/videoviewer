import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/services/subtitle_service.dart';
import 'package:javdb_app/services/subtitle_sync_service.dart';
import 'package:javdb_app/widgets/subtitle_panel.dart';
import 'package:shared_preferences/shared_preferences.dart';

LoadedSubtitle _sub(List<SubCue> cues,
    {String name = 'a', String source = 'subtitlecat'}) {
  return LoadedSubtitle(
    code: 'ABC-123',
    source: source,
    lang: 'zh',
    name: name,
    cues: cues,
  );
}

void main() {
  const cues = [
    SubCue(Duration(seconds: 2), Duration(seconds: 4), '第一句'),
    SubCue(Duration(seconds: 10), Duration(seconds: 12), '第二句'),
    SubCue(Duration(seconds: 20), Duration(seconds: 22), '第三句'),
  ];

  group('SubtitleTiming', () {
    test('offset shifts display and lookup symmetrically', () {
      const timing = SubtitleTiming(offsetMs: 1500);
      const source = Duration(seconds: 10);
      expect(timing.displayTime(source), const Duration(milliseconds: 11500));
      expect(
          timing.sourcePosition(const Duration(milliseconds: 11500)), source);
    });

    test('rate stretches by fps ratio and inverts on lookup', () {
      const timing = SubtitleTiming(rate: 1.0427);
      const source = Duration(minutes: 10);
      final shown = timing.displayTime(source);
      expect(shown.inMilliseconds, (600000 * 1.0427).round());
      expect(timing.sourcePosition(shown), source);
      // 组合 rate + offset 也能往返。
      const combo = SubtitleTiming(offsetMs: -3000, rate: 0.959);
      const p = Duration(minutes: 3, seconds: 7);
      expect(combo.sourcePosition(combo.displayTime(p)), p);
    });

    test('offsetForAnchor aligns cue start to player position', () {
      const timing = SubtitleTiming(offsetMs: 999, rate: 1.0427);
      const cueStart = Duration(seconds: 30);
      const position = Duration(seconds: 33);
      final offset = timing.offsetForAnchor(cueStart, position);
      expect(
        offset,
        position.inMilliseconds - (cueStart.inMilliseconds * 1.0427).round(),
      );
      final aligned = timing.copyWith(offsetMs: offset);
      expect(
        aligned.displayTime(cueStart).inMilliseconds,
        closeTo(position.inMilliseconds, 1),
      );
    });

    test('neutral detection', () {
      expect(SubtitleTiming.neutral.isNeutral, isTrue);
      expect(const SubtitleTiming(offsetMs: 100).isNeutral, isFalse);
      expect(const SubtitleTiming(rate: 1.0427).isNeutral, isFalse);
    });

    test('converts player position into cue lookup', () {
      const timing = SubtitleTiming(offsetMs: 5000, rate: 1.0);
      const playerPos = Duration(seconds: 16);
      final cue = SubtitleService.cueAt(cues, timing.sourcePosition(playerPos));
      expect(cue?.text, '第二句');
      // 未修正时同一播放进度不会命中该句。
      expect(SubtitleService.cueAt(cues, playerPos), isNull);
    });
  });

  group('timingKey', () {
    test('isolates by code, playback source and subtitle fingerprint', () {
      final base = SubtitleService.timingKey(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: _sub(cues),
      );
      expect(base, isNotEmpty);

      expect(
        SubtitleService.timingKey(
          code: 'ABC-123',
          playbackSource: 'jable',
          subtitle: _sub(cues),
        ),
        isNot(base),
      );
      expect(
        SubtitleService.timingKey(
          code: 'ABC-123',
          playbackSource: 'missav',
          subtitle: _sub(cues, name: 'b'),
        ),
        isNot(base),
      );
      expect(
        SubtitleService.timingKey(
          code: 'ABC-123',
          playbackSource: 'missav',
          subtitle: _sub(cues.sublist(0, 2)),
        ),
        isNot(base),
      );
      expect(
        SubtitleService.timingKey(
          code: 'ABC-123',
          playbackSource: 'missav',
          subtitle: _sub(cues, source: 'avsubtitles'),
        ),
        isNot(base),
      );
    });

    test('same context yields stable key; no subtitle yields empty', () {
      final a = SubtitleService.timingKey(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: _sub(cues),
      );
      final b = SubtitleService.timingKey(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: _sub(cues),
      );
      expect(a, b);
      expect(
        SubtitleService.timingKey(
          code: 'ABC-123',
          playbackSource: 'missav',
          subtitle: null,
        ),
        isEmpty,
      );
    });

    test('matches the Go backend fixture byte-for-byte', () {
      final key = SubtitleService.timingKey(
        code: 'ABC-1',
        playbackSource: 'missav|',
        subtitle: const LoadedSubtitle(
          code: 'ABC-1',
          source: '',
          lang: 'zh',
          name: 'sub.srt',
          cues: [
            SubCue(Duration(milliseconds: 1000), Duration(milliseconds: 2000),
                'x'),
          ],
        ),
      );
      expect(key, 'ABC-1|missav||/sub.srt/1/1000/2000');
    });
  });

  group('timing source and persistence', () {
    final svc = SubtitleService.instance;
    final sub = _sub(cues);
    final key = SubtitleService.timingKey(
      code: 'ABC-123',
      playbackSource: 'missav',
      subtitle: sub,
    );

    setUp(() {
      TestWidgetsFlutterBinding.ensureInitialized();
    });

    tearDown(() {
      // 恢复可能存在的条目再重置，确保单例跨测试不残留。
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      svc.resetTiming();
      svc.bindTimelineContext(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: null,
      );
      svc.unmarkSyncIgnored(key);
    });

    test('v1 entries migrate to manual source', () async {
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: null);
      SharedPreferences.setMockInitialValues({
        'subs.timing.v1': jsonEncode({
          key: {'offset': 7300, 'rate': 1.0},
        }),
      });
      await svc.loadSettings();
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      expect(svc.offsetMs, 7300);
      expect(svc.timingSource, TimingSource.manual);
    });

    test('v2 entry restores server source and values', () async {
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: null);
      SharedPreferences.setMockInitialValues({
        'subs.timing.v2': jsonEncode({
          key: {'offset': -7000, 'rate': 1.0427, 'source': 'server'},
        }),
      });
      await svc.loadSettings();
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      expect(svc.offsetMs, -7000);
      expect(svc.rate, closeTo(1.0427, 1e-9));
      expect(svc.timingSource, TimingSource.server);
    });

    test('server timing applies but never overrides manual', () {
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      expect(
        svc.applyServerTiming(key: key, offsetMs: -7214, rate: 1.0),
        isTrue,
      );
      expect(svc.offsetMs, -7214);
      expect(svc.timingSource, TimingSource.server);

      svc.setOffsetMs(1000);
      expect(svc.timingSource, TimingSource.manual);
      expect(
        svc.applyServerTiming(key: key, offsetMs: -5000, rate: 1.0),
        isFalse,
      );
      expect(svc.offsetMs, 1000);
      // 用户主动「应用建议」可覆盖手动调整。
      expect(
        svc.applyServerTiming(
            key: key, offsetMs: -5000, rate: 1.0, force: true),
        isTrue,
      );
      expect(svc.offsetMs, -5000);
    });

    test('ignored key blocks automatic apply and can be forced', () async {
      SharedPreferences.setMockInitialValues({
        'subs.sync.ignored.v1': jsonEncode([key]),
      });
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: null);
      await svc.loadSettings();
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      expect(svc.isSyncIgnored(key), isTrue);
      expect(
        svc.applyServerTiming(key: key, offsetMs: -5000, rate: 1.0),
        isFalse,
      );
      expect(
        svc.applyServerTiming(
            key: key, offsetMs: -5000, rate: 1.0, force: true),
        isTrue,
      );
      expect(svc.isSyncIgnored(key), isFalse);
    });

    test('apply rejects stale keys', () {
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      expect(
        svc.applyServerTiming(
            key: 'other|source|/x.srt/1/0/1', offsetMs: 1, rate: 1),
        isFalse,
      );
      expect(svc.offsetMs, 0);
    });

    test('reset clears values and source', () {
      svc.bindTimelineContext(
          code: 'ABC-123', playbackSource: 'missav', subtitle: sub);
      svc.applyServerTiming(key: key, offsetMs: -3000, rate: 1.0, force: true);
      svc.resetTiming();
      expect(svc.timing.isNeutral, isTrue);
      expect(svc.timingSource, TimingSource.none);
    });
  });

  group('SubtitleSidePanel', () {
    final svc = SubtitleService.instance;

    Widget wrap(Widget child) => MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.centerRight,
              child: SizedBox(width: 260, child: child),
            ),
          ),
        );

    SubtitleSidePanel panel(Duration Function() position) => SubtitleSidePanel(
          movieNumber: 'ABC-123',
          currentSubtitleLabel: '中文 · subtitlecat',
          currentPosition: position,
          onClose: () {},
        );

    Future<void> pumpPanel(WidgetTester tester, Widget panel) async {
      tester.view.physicalSize = const Size(400, 1400);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      await tester.pumpWidget(wrap(panel));
      await tester.pump();
    }

    setUp(() {
      svc.bindTimelineContext(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: _sub(cues),
      );
    });

    tearDown(() {
      svc.bindTimelineContext(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: null,
      );
      svc.resetTiming();
    });

    testWidgets('offset steps and fps presets update timing', (tester) async {
      await pumpPanel(tester, panel(() => const Duration(seconds: 3)));
      expect(find.text('0.0s · ×1.000'), findsOneWidget);

      await tester.tap(find.text('+30s'));
      await tester.pump();
      expect(svc.offsetMs, 30000);
      expect(find.text('+30.0s · ×1.000'), findsOneWidget);

      await tester.tap(find.text('×1.043'));
      await tester.pump();
      expect(svc.rate, closeTo(1.0427, 1e-6));
      expect(find.text('+30.0s · ×1.043'), findsOneWidget);

      await tester.tap(find.text('重置时间轴'));
      await tester.pump();
      expect(svc.timing.isNeutral, isTrue);
      expect(find.text('0.0s · ×1.000'), findsOneWidget);
    });

    testWidgets('anchor sheet aligns selected cue to current position',
        (tester) async {
      await pumpPanel(tester, panel(() => Duration.zero));
      await tester.tap(find.text('锚点同步：点选正在听到的台词'));
      await tester.pumpAndSettle();
      expect(find.text('第二句'), findsOneWidget);

      await tester.tap(find.text('第二句'));
      await tester.pumpAndSettle();
      expect(svc.offsetMs, -10000);
      expect(find.text('-10.0s · ×1.000'), findsOneWidget);

      // 等 SnackBar 计时结束，避免测试结束时仍有挂起定时器。
      await tester.pump(const Duration(seconds: 5));
      await tester.pumpAndSettle();
    });

    testWidgets('timing controls disabled without subtitle', (tester) async {
      svc.bindTimelineContext(
        code: 'ABC-123',
        playbackSource: 'missav',
        subtitle: null,
      );
      await pumpPanel(tester, panel(() => Duration.zero));

      await tester.tap(find.text('+0.1s'));
      await tester.pump();
      expect(svc.offsetMs, 0);
      final anchor = tester.widget<OutlinedButton>(
        find.ancestor(
          of: find.text('锚点同步：点选正在听到的台词'),
          matching: find.byWidgetPredicate((w) => w is OutlinedButton),
        ),
      );
      expect(anchor.onPressed, isNull);
    });

    testWidgets('shows high-confidence suggestion and applies it on tap',
        (tester) async {
      var applied = false;
      await pumpPanel(
        tester,
        SubtitleSidePanel(
          movieNumber: 'ABC-123',
          currentSubtitleLabel: '中文 · subtitlecat',
          currentPosition: () => Duration.zero,
          onClose: () {},
          syncSuggestion: const SubsyncResult(
            offsetMs: -7200,
            rate: 1,
            confidence: 'high',
            fitRmsMs: 42,
            asrVerified: true,
          ),
          onApplySuggestion: () => applied = true,
        ),
      );

      expect(find.textContaining('建议 -7.2s'), findsOneWidget);
      expect(find.textContaining('高置信度'), findsOneWidget);
      expect(find.textContaining('ASR 印证'), findsOneWidget);

      await tester.tap(find.text('应用建议'));
      await tester.pump();
      expect(applied, isTrue);
    });

    testWidgets('shows unavailable reason and ignored state', (tester) async {
      await pumpPanel(
        tester,
        SubtitleSidePanel(
          movieNumber: 'ABC-123',
          currentSubtitleLabel: '中文 · subtitlecat',
          currentPosition: () => Duration.zero,
          onClose: () {},
          syncIssue: 'alass/ffmpeg/ffprobe 不可用',
        ),
      );
      expect(find.textContaining('自动校准不可用'), findsOneWidget);

      final key = svc.currentTimingKey!;
      svc.markSyncIgnored(key);
      await pumpPanel(tester, panel(() => Duration.zero));
      expect(find.text('已忽略自动校准建议'), findsOneWidget);
      svc.unmarkSyncIgnored(key);
    });
  });
}
