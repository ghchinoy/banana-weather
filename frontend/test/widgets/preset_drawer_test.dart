import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:material_ui/material_ui.dart';
import 'package:provider/provider.dart';

import 'package:frontend/models/preset.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:frontend/widgets/preset_drawer.dart';

class _StubWeatherProvider extends WeatherProvider {
  _StubWeatherProvider(this._stubPresets);

  final List<Preset> _stubPresets;

  @override
  List<Preset> get presets => _stubPresets;

  @override
  Future<void> fetchPresets() async {
    // No-op in widget test.
  }
}

List<SemanticsNode> _collectImageNodes(WidgetTester tester) {
  final imageNodes = <SemanticsNode>[];
  void visit(SemanticsNode node) {
    final data = node.getSemanticsData();
    if (data.flagsCollection.isImage) {
      imageNodes.add(node);
    }
    node.visitChildren((child) {
      visit(child);
      return true;
    });
  }

  void visitOwner(PipelineOwner owner) {
    final root = owner.semanticsOwner?.rootSemanticsNode;
    if (root != null) {
      visit(root);
    }
    owner.visitChildren(visitOwner);
  }

  visitOwner(tester.binding.rootPipelineOwner);
  return imageNodes;
}

void main() {
  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  testWidgets(
    'PresetDrawer excludes 40x40 thumbnails and fallback Icons.image from semantics',
    (WidgetTester tester) async {
      final handle = tester.ensureSemantics();
      final provider = _StubWeatherProvider([
        Preset(
          id: 'sf',
          name: 'San Francisco',
          category: 'Cities',
          imageUrl: 'https://example.invalid/sf.png',
          videoUrl: 'https://example.invalid/sf.mp4',
          altText: 'Foggy 58°F in San Francisco.',
        ),
        Preset(
          id: 'tokyo',
          name: 'Tokyo',
          category: 'Cities',
          imageUrl: 'https://example.invalid/tokyo.png',
          videoUrl: 'https://example.invalid/tokyo.mp4',
        ),
      ]);

      try {
        await tester.pumpWidget(
          ChangeNotifierProvider<WeatherProvider>.value(
            value: provider,
            child: const MaterialApp(
              home: Scaffold(
                body: PresetDrawer(),
              ),
            ),
          ),
        );
        await tester.pump();

        // Expand the "Cities" category to render the preset ListTiles.
        await tester.tap(find.text('Cities'));
        await tester.pumpAndSettle();

        expect(find.text('San Francisco'), findsOneWidget);
        expect(find.text('Tokyo'), findsOneWidget);

        // All Image widgets in the drawer must be excluded from semantics.
        final drawerImages =
            tester.widgetList<Image>(find.byType(Image)).toList();
        expect(drawerImages, hasLength(2));
        for (final img in drawerImages) {
          expect(img.excludeFromSemantics, isTrue);
        }

        // Every preset ListTile leading must be wrapped in ExcludeSemantics.
        final sfTile = tester.widget<ListTile>(
          find.ancestor(
            of: find.text('San Francisco'),
            matching: find.byType(ListTile),
          ),
        );
        expect(sfTile.leading, isA<ExcludeSemantics>());

        // Zero image semantic nodes should be exposed in the drawer.
        expect(_collectImageNodes(tester), isEmpty);
      } finally {
        handle.dispose();
        provider.dispose();
      }
    },
  );
}
