import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:video_player/video_player.dart';

import 'package:frontend/widgets/weather_media_view.dart';

// Minimal valid 1x1 transparent PNG
const String _validPngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=';

class _FakeVideoController extends ValueNotifier<VideoPlayerValue>
    implements VideoPlayerController {
  _FakeVideoController()
      : super(
          const VideoPlayerValue(
            duration: Duration(seconds: 5),
            size: Size(720, 1280),
            isInitialized: true,
          ),
        );

  @override
  int get playerId => VideoPlayerController.kUninitializedPlayerId;

  @override
  Future<void> dispose() async {
    super.dispose();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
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
  group('WeatherMediaView semantics', () {
    testWidgets(
      'excludes placeholder asset from semantics when no forecast media is loaded',
      (WidgetTester tester) async {
        final handle = tester.ensureSemantics();
        try {
          await tester.pumpWidget(
            const MaterialApp(
              home: Scaffold(
                body: SizedBox(
                  width: 360,
                  height: 640,
                  child: WeatherMediaView(
                    imageBytes: null,
                    imageUrl: null,
                    city: null,
                    altText: null,
                    videoController: null,
                    isVideoInitialized: false,
                  ),
                ),
              ),
            ),
          );

          final imageWidget = tester.widget<Image>(find.byType(Image));
          expect(imageWidget.excludeFromSemantics, isTrue);
          expect(_collectImageNodes(tester), isEmpty);
        } finally {
          handle.dispose();
        }
      },
    );

    testWidgets(
      'exposes single semantic image node with alt_text when forecast image is loaded',
      (WidgetTester tester) async {
        final handle = tester.ensureSemantics();
        try {
          final bytes = Uint8List.fromList(base64Decode(_validPngBase64));
          const alt =
              'Sunny 72°F in San Francisco with a miniature Golden Gate Bridge.';

          await tester.pumpWidget(
            MaterialApp(
              home: Scaffold(
                body: SizedBox(
                  width: 360,
                  height: 640,
                  child: WeatherMediaView(
                    imageBytes: bytes,
                    imageUrl: null,
                    city: 'San Francisco',
                    altText: alt,
                    videoController: null,
                    isVideoInitialized: false,
                  ),
                ),
              ),
            ),
          );

          final imageNodes = _collectImageNodes(tester);
          expect(imageNodes, hasLength(1));
          expect(imageNodes.single.label, alt);
        } finally {
          handle.dispose();
        }
      },
    );

    testWidgets(
      'falls back to city-based label when alt_text is absent',
      (WidgetTester tester) async {
        final handle = tester.ensureSemantics();
        try {
          final bytes = Uint8List.fromList(base64Decode(_validPngBase64));

          await tester.pumpWidget(
            MaterialApp(
              home: Scaffold(
                body: SizedBox(
                  width: 360,
                  height: 640,
                  child: WeatherMediaView(
                    imageBytes: bytes,
                    imageUrl: null,
                    city: 'Tokyo',
                    altText: null,
                    videoController: null,
                    isVideoInitialized: false,
                  ),
                ),
              ),
            ),
          );

          final imageNodes = _collectImageNodes(tester);
          expect(imageNodes, hasLength(1));
          expect(imageNodes.single.label, 'Weather forecast art for Tokyo');
        } finally {
          handle.dispose();
        }
      },
    );

    testWidgets(
      'merges VideoPlayer into the single WeatherMediaView semantic node with animated label',
      (WidgetTester tester) async {
        final handle = tester.ensureSemantics();
        final controller = _FakeVideoController();
        try {
          final bytes = Uint8List.fromList(base64Decode(_validPngBase64));
          const alt =
              'Rainy 55°F in London with miniature Big Ben and umbrellas.';

          await tester.pumpWidget(
            MaterialApp(
              home: Scaffold(
                body: SizedBox(
                  width: 360,
                  height: 640,
                  child: WeatherMediaView(
                    imageBytes: bytes,
                    imageUrl: null,
                    city: 'London',
                    altText: alt,
                    videoController: controller,
                    isVideoInitialized: true,
                  ),
                ),
              ),
            ),
          );

          expect(find.byType(VideoPlayer), findsOneWidget);
          final imageNodes = _collectImageNodes(tester);
          expect(imageNodes, hasLength(1));
          expect(imageNodes.single.label, 'Animated weather scene: $alt');
        } finally {
          handle.dispose();
          await controller.dispose();
        }
      },
    );
  });
}
