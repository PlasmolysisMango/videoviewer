import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/services/subtitle_service.dart';
import 'package:javdb_app/widgets/subtitle_panel.dart';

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
  });
}
