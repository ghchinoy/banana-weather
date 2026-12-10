import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/widgets/media_overlay_action_button.dart';
import 'package:material_ui/material_ui.dart';

import 'contrast_utils.dart';

void main() {
  group('MediaOverlayActionButton', () {
    testWidgets('meets 48x48 interactive hit target and single accessible name',
        (WidgetTester tester) async {
      int taps = 0;
      final semanticsHandle = tester.ensureSemantics();
      try {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: Center(
                child: MediaOverlayActionButton(
                  icon: Icons.refresh,
                  tooltip: 'Regenerate weather art',
                  onPressed: () => taps++,
                ),
              ),
            ),
          ),
        );

        final inkWellFinder = find.byType(InkWell);
        expect(inkWellFinder, findsOneWidget);
        final inkWellSize = tester.getSize(inkWellFinder);
        expect(inkWellSize.width, greaterThanOrEqualTo(48.0));
        expect(inkWellSize.height, greaterThanOrEqualTo(48.0));

        // Verify Tooltip exists and Semantics exposes a single non-duplicated accessible name.
        expect(find.byTooltip('Regenerate weather art'), findsOneWidget);
        final node = tester.getSemantics(find.byType(MediaOverlayActionButton));
        final data = node.getSemanticsData();
        expect(data.flagsCollection.isButton, isTrue);
        expect(data.tooltip, 'Regenerate weather art');
        expect(data.label, isEmpty);

        await tester.tap(inkWellFinder);
        expect(taps, 1);
      } finally {
        semanticsHandle.dispose();
      }
    });

    testWidgets('shows dual-contrast focus ring when focused via keyboard Tab',
        (WidgetTester tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Center(
              child: MediaOverlayActionButton(
                icon: Icons.download,
                tooltip: 'Download weather video',
                onPressed: () {},
              ),
            ),
          ),
        ),
      );

      BoxDecoration currentDecoration() {
        final container = tester.widget<AnimatedContainer>(
          find.byType(AnimatedContainer),
        );
        return container.decoration! as BoxDecoration;
      }

      expect(
        (currentDecoration().border! as Border).top.color,
        MediaOverlayActionButton.borderColor,
      );

      await tester.sendKeyEvent(LogicalKeyboardKey.tab);
      await tester.pumpAndSettle();

      final focusedDec = currentDecoration();
      expect(
        (focusedDec.border! as Border).top.color,
        MediaOverlayActionButton.focusRingColor,
      );
      expect(
        focusedDec.boxShadow?.first.color,
        MediaOverlayActionButton.focusOuterRingColor,
      );
    });

    test('achieves >= 3:1 non-text and >= 12:1 icon contrast across backgrounds',
        () {
      const testBackgrounds = [
        Color(0xFFFFFFFF), // White clouds
        Color(0xFF87CEEB), // Bright sky blue
        Color(0xFF808080), // Mid gray
        Color(0xFF000000), // Night scene
      ];

      for (final bg in testBackgrounds) {
        final compositedScrim = compositeOver(
          MediaOverlayActionButton.scrimColor,
          bg,
        );
        final iconVsScrim = contrastRatio(
          MediaOverlayActionButton.iconColor,
          compositedScrim,
        );
        expect(iconVsScrim, greaterThanOrEqualTo(12.0));

        // Either the scrim or its crisp 1px border must clear >= 3:1 against bg.
        final scrimVsBg = contrastRatio(compositedScrim, bg);
        final borderComposite = compositeOver(
          MediaOverlayActionButton.borderColor,
          bg,
        );
        final borderVsBg = contrastRatio(borderComposite, bg);
        expect(
          scrimVsBg >= 3.0 || borderVsBg >= 3.0,
          isTrue,
          reason:
              'Button boundary must clear 3:1 against $bg (scrim=$scrimVsBg, border=$borderVsBg)',
        );
      }
    });
  });
}
