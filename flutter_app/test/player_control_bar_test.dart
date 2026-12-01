import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:javdb_app/widgets/player_control_bar.dart';

Widget _bar({VoidCallback? onSubtitle}) => MaterialApp(
      home: Scaffold(
        backgroundColor: Colors.black,
        body: Align(
          alignment: Alignment.bottomCenter,
          child: PlayerControlBar(
            playing: true,
            onPlayPause: () {},
            position: const Duration(minutes: 1, seconds: 23),
            duration: const Duration(minutes: 45, seconds: 6),
            onSeekTo: (_) {},
            qualityLabels: const ['1080P', '720P'],
            currentQuality: 0,
            onQualityChanged: (_) {},
            rate: 1.0,
            onRateChanged: (_) {},
            isFullscreen: false,
            onToggleFullscreen: () {},
            onOpenSubtitleSettings: onSubtitle,
            subtitleOn: true,
          ),
        ),
      ),
    );

void main() {
  testWidgets('portrait bar gives the slider the full row', (tester) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(_bar(onSubtitle: () {}));

    final barWidth = tester.getSize(find.byType(PlayerControlBar)).width;
    final sliderWidth = tester.getSize(find.byType(Slider)).width;
    // Compact layout gives the slider its own row: nearly the whole bar width.
    if (sliderWidth < barWidth - 24) {
      fail('portrait slider is $sliderWidth wide in a $barWidth bar, '
          'want the full row');
    }
  });

  testWidgets('wide bar keeps a single row', (tester) async {
    tester.view.physicalSize = const Size(900, 600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);

    await tester.pumpWidget(_bar(onSubtitle: () {}));

    final slider = find.byType(Slider);
    final play = find.byIcon(Icons.pause);
    final bar = tester.getRect(find.byType(PlayerControlBar));
    final sliderRect = tester.getRect(slider);
    final playRect = tester.getRect(play);
    // Single row: play button center sits on the same horizontal band as the
    // slider, and the slider still keeps the bulk of the width.
    if ((playRect.center.dy - sliderRect.center.dy).abs() > 4) {
      fail('play and slider should share one row in wide layout');
    }
    if (sliderRect.width < 380) {
      fail('wide slider is ${sliderRect.width} wide, want >= 380');
    }
    if (bar.height > 72) {
      fail('wide bar height ${bar.height} suggests stacked layout');
    }
  });
}