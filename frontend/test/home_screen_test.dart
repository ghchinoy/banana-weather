import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/providers/theme_provider.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:frontend/screens/home_screen.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:provider/provider.dart';

// Minimal valid 1x1 transparent PNG
const String _validPngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=';

class _TestWeatherProvider extends WeatherProvider {
  _TestWeatherProvider({
    super.clientFactory,
    super.base64Decoder,
  });

  @override
  Future<void> fetchCurrentLocation() async {
    // Skip platform Geolocator DBus/channel calls in widget tests.
  }
}

void main() {
  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  group('HomeScreen status timer isolation and cached image rendering', () {
    testWidgets(
      'decodes base64 once and does not rebuild Image.memory across 15 timer ticks (60s)',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1440, 1800);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        int decodeCount = 0;
        final controller = StreamController<List<int>>();

        final weatherProvider = _TestWeatherProvider(
          clientFactory: () => MockClient.streaming((request, bodyStream) async {
            return http.StreamedResponse(
              controller.stream,
              200,
              headers: {'content-type': 'text/event-stream'},
            );
          }),
          base64Decoder: (input) {
            decodeCount++;
            return base64Decode(input);
          },
        );
        final themeProvider = ThemeProvider();

        await tester.pumpWidget(
          MultiProvider(
            providers: [
              ChangeNotifierProvider<WeatherProvider>.value(
                value: weatherProvider,
              ),
              ChangeNotifierProvider<ThemeProvider>.value(
                value: themeProvider,
              ),
            ],
            child: const MaterialApp(
              home: HomeScreen(),
            ),
          ),
        );

        await weatherProvider.fetchWeather(city: 'San Francisco');

        // Emit result event with valid base64 PNG, then Animating status
        final resultPayload = json.encode({
          'city': 'San Francisco',
          'image_base64': _validPngBase64,
        });
        controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
        controller.add(
          utf8.encode('event: status\ndata: Animating with Veo 3.1...\n\n'),
        );
        await tester.pump();
        await tester.pump();

        expect(decodeCount, 1);

        final imageFinder = find.byType(Image);
        expect(imageFinder, findsOneWidget);
        final initialImageWidget = tester.widget<Image>(imageFinder);
        expect(initialImageWidget.image, isA<MemoryImage>());
        expect(
          identical(
            (initialImageWidget.image as MemoryImage).bytes,
            weatherProvider.imageBytes,
          ),
          isTrue,
        );

        expect(
          find.text('Animating (Veo 3.1)... this may take a minute...'),
          findsOneWidget,
        );

        const expectedPhrases = [
          'this may take a minute...',
          'peeling back the layers of reality...',
          'summoning the banana spirits...',
          'rendering atmospheric vibes...',
          'teaching pixels to dance...',
          'consulting the cloud oracles...',
        ];

        int imageRebuildCount = 0;
        Image lastSeenImage = initialImageWidget;

        // Advance through 15 timer ticks (15 * 4s = 60s)
        for (int tick = 1; tick <= 15; tick++) {
          await tester.pump(const Duration(seconds: 4));

          final expectedPhrase = expectedPhrases[tick % expectedPhrases.length];
          expect(
            find.text('Animating (Veo 3.1)... $expectedPhrase'),
            findsOneWidget,
            reason: 'Status pill should update phrase on tick $tick',
          );

          final currentImageWidget = tester.widget<Image>(imageFinder);
          if (!identical(currentImageWidget, lastSeenImage)) {
            imageRebuildCount++;
            lastSeenImage = currentImageWidget;
          }
        }

        // Target: 1 base64Decode call (not 16) and 0 Image.memory rebuilds from timer ticks
        expect(decodeCount, 1);
        expect(imageRebuildCount, 0);
        expect(
          identical(tester.widget<Image>(imageFinder), initialImageWidget),
          isTrue,
        );

        // Stop animating via non-animating status update and verify timer stops cleanly
        controller.add(
          utf8.encode('event: status\ndata: Finalizing...\n\n'),
        );
        await tester.pump();
        await tester.pump();
        expect(find.text('Finalizing...'), findsOneWidget);

        // Clean up widget tree & stream
        await controller.close();
        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );
  });
}
