import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/providers/theme_provider.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:frontend/screens/home_screen.dart';
import 'package:frontend/widgets/accessible_icon_button.dart';
import 'package:frontend/widgets/media_overlay_action_button.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:provider/provider.dart';
import 'package:video_player/video_player.dart';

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

class _FakeVideoPlayerController extends ValueNotifier<VideoPlayerValue>
    implements VideoPlayerController {
  _FakeVideoPlayerController(this.uri)
      : super(const VideoPlayerValue.uninitialized());

  final Uri uri;

  @override
  int get playerId => VideoPlayerController.kUninitializedPlayerId;

  @override
  Future<void> initialize() async {
    value = const VideoPlayerValue(
      duration: Duration(seconds: 5),
      size: Size(720, 1280),
      isInitialized: true,
    );
  }

  @override
  Future<void> setVolume(double volume) async {}

  @override
  Future<void> setLooping(bool looping) async {
    value = value.copyWith(isLooping: looping);
  }

  @override
  Future<void> play() async {
    value = value.copyWith(isPlaying: true);
  }

  @override
  Future<void> pause() async {
    value = value.copyWith(isPlaying: false);
  }

  @override
  Future<void> dispose() async {
    super.dispose();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  group('HomeScreen cold-start placeholder', () {
    testWidgets(
      'renders optimized WebP placeholder asset on cold start',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final weatherProvider = _TestWeatherProvider();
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

        final imageFinder = find.byType(Image);
        expect(imageFinder, findsOneWidget);

        final imageWidget = tester.widget<Image>(imageFinder);
        expect(imageWidget.fit, BoxFit.cover);
        expect(imageWidget.image, isA<AssetImage>());
        expect(
          (imageWidget.image as AssetImage).assetName,
          'assets/images/placeholder_vertical.webp',
        );

        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );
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

  group('HomeScreen accessibility, scrim overlay buttons, and themed SnackBars',
      () {
    testWidgets(
      'AppBar theme toggle and error dismiss use AccessibleIconButton with >= 48x48 targets',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final controller = StreamController<List<int>>();
        final weatherProvider = _TestWeatherProvider(
          clientFactory: () => MockClient.streaming((request, bodyStream) async {
            return http.StreamedResponse(
              controller.stream,
              200,
              headers: {'content-type': 'text/event-stream'},
            );
          }),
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
            child: Consumer<ThemeProvider>(
              builder: (context, tp, _) => MaterialApp(
                theme: tp.lightTheme,
                darkTheme: tp.darkTheme,
                themeMode: tp.themeMode,
                home: const HomeScreen(),
              ),
            ),
          ),
        );

        // Theme toggle starts in dark mode -> label asks to switch to light theme.
        expect(find.byTooltip('Switch to light theme'), findsOneWidget);
        await tester.tap(find.byTooltip('Switch to light theme'));
        await tester.pump();
        expect(themeProvider.isDarkMode, isFalse);
        expect(find.byTooltip('Switch to dark theme'), findsOneWidget);

        // Emit error and verify error dismiss button is accessible and >= 48x48.
        await weatherProvider.fetchWeather(city: 'Atlantis');
        controller.add(utf8.encode('event: error\ndata: Failed to find city.\n\n'));
        await tester.pump();
        await tester.pump();

        final dismissFinder = find.byTooltip('Dismiss error message');
        expect(dismissFinder, findsOneWidget);
        expect(find.byType(AccessibleIconButton), findsNWidgets(2));
        final dismissSize = tester.getSize(dismissFinder);
        expect(dismissSize.width, greaterThanOrEqualTo(48.0));
        expect(dismissSize.height, greaterThanOrEqualTo(48.0));

        await tester.tap(dismissFinder);
        await tester.pump();
        expect(weatherProvider.error, isNull);

        await controller.close();
        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );

    testWidgets(
      'uses MediaOverlayActionButton and themed desktop-width SnackBar on download',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final controller = StreamController<List<int>>();
        final weatherProvider = _TestWeatherProvider(
          clientFactory: () => MockClient.streaming((request, bodyStream) async {
            return http.StreamedResponse(
              controller.stream,
              200,
              headers: {'content-type': 'text/event-stream'},
            );
          }),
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
            child: Consumer<ThemeProvider>(
              builder: (context, tp, _) => MaterialApp(
                theme: tp.lightTheme,
                darkTheme: tp.darkTheme,
                themeMode: tp.themeMode,
                home: const HomeScreen(),
              ),
            ),
          ),
        );

        await weatherProvider.fetchWeather(city: 'San Francisco');
        controller.add(
          utf8.encode(
            'event: result\ndata: ${json.encode({
              'city': 'San Francisco',
              'image_base64': _validPngBase64,
              'last_updated': '2026-12-09T12:00:00Z',
            })}\n\n',
          ),
        );
        // Use gs:// to skip platform VideoPlayer initialization in VM tests.
        controller.add(
          utf8.encode('event: video\ndata: gs://bucket/sf.mp4\n\n'),
        );
        await tester.pump();
        await tester.pump();

        expect(find.byKey(const Key('btn_regenerate')), findsOneWidget);
        expect(find.byKey(const Key('btn_download')), findsOneWidget);
        expect(find.byType(MediaOverlayActionButton), findsNWidgets(2));
        expect(find.byType(FloatingActionButton), findsNothing);

        await tester.tap(find.byKey(const Key('btn_download')));
        await tester.pump();

        final snackBar = tester.widget<SnackBar>(find.byType(SnackBar));
        expect(snackBar.backgroundColor, isNull); // Uses theme snackBarTheme
        expect(snackBar.width, 400.0);
        expect(find.text('Downloading San_Francisco_2026-12-09.mp4...'), findsOneWidget);

        await controller.close();
        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );
  });

  group('HomeScreen reflow, text scale, and responsive overlay bar', () {
    Future<void> pumpStatusPillScenario(
      WidgetTester tester, {
      required Size viewportSize,
      double textScaleFactor = 1.0,
    }) async {
      tester.view.physicalSize = viewportSize;
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final controller = StreamController<List<int>>();
      final weatherProvider = _TestWeatherProvider(
        clientFactory: () => MockClient.streaming((request, bodyStream) async {
          return http.StreamedResponse(
            controller.stream,
            200,
            headers: {'content-type': 'text/event-stream'},
          );
        }),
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
          child: MaterialApp(
            builder: (context, child) => MediaQuery(
              data: MediaQuery.of(context).copyWith(
                textScaler: TextScaler.linear(textScaleFactor),
              ),
              child: child!,
            ),
            home: const HomeScreen(),
          ),
        ),
      );

      await weatherProvider.fetchWeather(city: 'San Francisco');
      controller.add(
        utf8.encode(
          'event: status\ndata: Animating with Veo 3.1...\n\n',
        ),
      );
      await tester.pump();
      await tester.pump();

      // Advance one tick so the longest cycling phrase is displayed.
      await tester.pump(const Duration(seconds: 4));

      final statusTextFinder = find.text(
        'Animating (Veo 3.1)... peeling back the layers of reality...',
      );
      expect(statusTextFinder, findsOneWidget);
      expect(tester.takeException(), isNull);

      // Verify the status text stays horizontally within the 9:16 card bounds.
      final cardRect = tester.getRect(find.byType(AspectRatio).first);
      final textRect = tester.getRect(statusTextFinder);
      expect(textRect.left, greaterThanOrEqualTo(cardRect.left + 12.0));
      expect(textRect.right, lessThanOrEqualTo(cardRect.right - 12.0));

      await controller.close();
      await tester.pumpWidget(const SizedBox.shrink());
      weatherProvider.dispose();
      themeProvider.dispose();
    }

    testWidgets(
      'wraps status pill text without overflow at 320x568',
      (WidgetTester tester) async {
        await pumpStatusPillScenario(
          tester,
          viewportSize: const Size(320, 568),
        );
      },
    );

    testWidgets(
      'wraps status pill text without overflow at 1280x800 with 2.0x text scale',
      (WidgetTester tester) async {
        await pumpStatusPillScenario(
          tester,
          viewportSize: const Size(1280, 800),
          textScaleFactor: 2.0,
        );
      },
    );

    testWidgets(
      'wraps status pill text without overflow at 667x375 landscape',
      (WidgetTester tester) async {
        await pumpStatusPillScenario(
          tester,
          viewportSize: const Size(667, 375),
        );
      },
    );

    testWidgets(
      'keeps btn_download, btn_play_pause, and btn_regenerate non-overlapping with 48x48 targets at 667x375',
      (WidgetTester tester) async {
        tester.view.physicalSize = const Size(667, 375);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final controller = StreamController<List<int>>();
        final weatherProvider = _TestWeatherProvider(
          clientFactory: () => MockClient.streaming((request, bodyStream) async {
            return http.StreamedResponse(
              controller.stream,
              200,
              headers: {'content-type': 'text/event-stream'},
            );
          }),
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
            child: MaterialApp(
              home: HomeScreen(
                videoControllerBuilder: (uri) =>
                    _FakeVideoPlayerController(uri),
              ),
            ),
          ),
        );

        await weatherProvider.fetchWeather(city: 'San Francisco');
        controller.add(
          utf8.encode(
            'event: result\ndata: ${json.encode({
              'city': 'San Francisco',
              'image_base64': _validPngBase64,
            })}\n\n',
          ),
        );
        controller.add(
          utf8.encode('event: video\ndata: https://example.com/sf.mp4\n\n'),
        );
        await tester.pump();
        await tester.pump();
        await tester.pump();

        expect(tester.takeException(), isNull);

        final downloadFinder = find.byKey(const Key('btn_download'));
        final playPauseFinder = find.byKey(const Key('btn_play_pause'));
        final regenerateFinder = find.byKey(const Key('btn_regenerate'));

        expect(downloadFinder, findsOneWidget);
        expect(playPauseFinder, findsOneWidget);
        expect(regenerateFinder, findsOneWidget);

        final downloadRect = tester.getRect(downloadFinder);
        final playPauseRect = tester.getRect(playPauseFinder);
        final regenerateRect = tester.getRect(regenerateFinder);

        // Each button must preserve >= 48x48 tap targets.
        for (final rect in [downloadRect, playPauseRect, regenerateRect]) {
          expect(rect.width, greaterThanOrEqualTo(48.0));
          expect(rect.height, greaterThanOrEqualTo(48.0));
        }

        // Buttons must not overlap horizontally.
        expect(downloadRect.overlaps(playPauseRect), isFalse);
        expect(playPauseRect.overlaps(regenerateRect), isFalse);
        expect(downloadRect.overlaps(regenerateRect), isFalse);
        expect(downloadRect.right, lessThanOrEqualTo(playPauseRect.left));
        expect(playPauseRect.right, lessThanOrEqualTo(regenerateRect.left));

        // All buttons stay within the card bounds.
        final cardRect = tester.getRect(find.byType(AspectRatio).first);
        expect(downloadRect.left, greaterThanOrEqualTo(cardRect.left));
        expect(regenerateRect.right, lessThanOrEqualTo(cardRect.right));

        await controller.close();
        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );

    testWidgets(
      'wraps overlay buttons below 160px card width and caps status pill height at 45% on 200% scale landscape',
      (WidgetTester tester) async {
        // 500x320 -> AppBar 56px -> body height 264px -> 9:16 card width = 148.5px (< 160px).
        tester.view.physicalSize = const Size(500, 320);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        final controller = StreamController<List<int>>();
        final weatherProvider = _TestWeatherProvider(
          clientFactory: () => MockClient.streaming((request, bodyStream) async {
            return http.StreamedResponse(
              controller.stream,
              200,
              headers: {'content-type': 'text/event-stream'},
            );
          }),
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
            child: MaterialApp(
              builder: (context, child) => MediaQuery(
                data: MediaQuery.of(context).copyWith(
                  textScaler: const TextScaler.linear(2.0),
                ),
                child: child!,
              ),
              home: HomeScreen(
                videoControllerBuilder: (uri) =>
                    _FakeVideoPlayerController(uri),
              ),
            ),
          ),
        );

        await weatherProvider.fetchWeather(city: 'San Francisco');
        controller.add(
          utf8.encode(
            'event: result\ndata: ${json.encode({
              'city': 'San Francisco',
              'image_base64': _validPngBase64,
            })}\n\n',
          ),
        );
        controller.add(
          utf8.encode('event: video\ndata: https://example.com/sf.mp4\n\n'),
        );
        controller.add(
          utf8.encode('event: status\ndata: Animating with Veo 3.1...\n\n'),
        );
        await tester.pump();
        await tester.pump();
        await tester.pump();

        expect(tester.takeException(), isNull);

        // Below 160px card width, action bar falls back to Wrap.
        expect(find.byType(Wrap), findsOneWidget);

        final cardRect = tester.getRect(find.byType(AspectRatio).first);
        final pillScrollRect = tester.getRect(
          find.byType(SingleChildScrollView),
        );
        expect(
          pillScrollRect.height,
          lessThanOrEqualTo(cardRect.height * 0.45),
        );

        final downloadRect = tester.getRect(find.byKey(const Key('btn_download')));
        final playPauseRect = tester.getRect(find.byKey(const Key('btn_play_pause')));
        final regenerateRect = tester.getRect(find.byKey(const Key('btn_regenerate')));
        for (final rect in [downloadRect, playPauseRect, regenerateRect]) {
          expect(rect.width, greaterThanOrEqualTo(48.0));
          expect(rect.height, greaterThanOrEqualTo(48.0));
        }
        expect(downloadRect.overlaps(playPauseRect), isFalse);
        expect(playPauseRect.overlaps(regenerateRect), isFalse);
        expect(downloadRect.overlaps(regenerateRect), isFalse);

        await controller.close();
        await tester.pumpWidget(const SizedBox.shrink());
        weatherProvider.dispose();
        themeProvider.dispose();
      },
    );
  });
}
