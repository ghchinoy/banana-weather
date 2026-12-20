import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:material_ui/material_ui.dart';
import 'package:provider/provider.dart';
import 'package:video_player/video_player.dart';

import 'package:frontend/providers/theme_provider.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:frontend/screens/home_screen.dart';
import 'package:frontend/widgets/media_overlay_action_button.dart';

class _FakeWeatherProvider extends WeatherProvider {
  String? _mockCity;
  String? _mockVideoUrl;
  String? _mockStatusMessage;
  bool _mockIsLoading = false;
  bool _mockIsPresetLoaded = false;

  @override
  String? get city => _mockCity;

  @override
  String? get videoUrl => _mockVideoUrl;

  @override
  String? get statusMessage => _mockStatusMessage;

  @override
  bool get isLoading => _mockIsLoading;

  @override
  bool get isPresetLoaded => _mockIsPresetLoaded;

  @override
  Future<void> fetchCurrentLocation() async {
    // No-op in tests to avoid geolocator and network calls.
  }

  void setStateForTest({
    String? city,
    String? videoUrl,
    String? statusMessage,
    bool isLoading = false,
    bool isPresetLoaded = false,
  }) {
    _mockCity = city;
    _mockVideoUrl = videoUrl;
    _mockStatusMessage = statusMessage;
    _mockIsLoading = isLoading;
    _mockIsPresetLoaded = isPresetLoaded;
    notifyListeners();
  }
}

class _FakeVideoPlayerController extends ValueNotifier<VideoPlayerValue>
    implements VideoPlayerController {
  _FakeVideoPlayerController(
    this.uri, {
    this.initializeCompleter,
    this.throwOnAutoplay = false,
  }) : super(const VideoPlayerValue.uninitialized());

  final Uri uri;
  final Completer<void>? initializeCompleter;
  final bool throwOnAutoplay;

  int initializeCalls = 0;
  int playCalls = 0;
  int pauseCalls = 0;
  int disposeCalls = 0;
  double? volume;
  bool? looping;

  @override
  int get playerId => VideoPlayerController.kUninitializedPlayerId;

  @override
  Future<void> initialize() async {
    initializeCalls++;
    if (initializeCompleter != null) {
      await initializeCompleter!.future;
    }
    value = const VideoPlayerValue(
      duration: Duration(seconds: 5),
      size: Size(720, 1280),
      isInitialized: true,
    );
  }

  @override
  Future<void> setVolume(double volume) async {
    this.volume = volume;
  }

  @override
  Future<void> setLooping(bool looping) async {
    this.looping = looping;
    value = value.copyWith(isLooping: looping);
  }

  @override
  Future<void> play() async {
    playCalls++;
    if (throwOnAutoplay && playCalls == 1) {
      throw Exception('NotAllowedError: play() failed');
    }
    value = value.copyWith(isPlaying: true);
  }

  @override
  Future<void> pause() async {
    pauseCalls++;
    value = value.copyWith(isPlaying: false);
  }

  @override
  Future<void> dispose() async {
    disposeCalls++;
    super.dispose();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget _buildTestApp({
  required _FakeWeatherProvider weatherProvider,
  required VideoPlayerController Function(Uri url) controllerBuilder,
  bool disableAnimations = false,
}) {
  return MultiProvider(
    providers: [
      ChangeNotifierProvider<WeatherProvider>.value(value: weatherProvider),
      ChangeNotifierProvider<ThemeProvider>(create: (_) => ThemeProvider()),
    ],
    child: MaterialApp(
      home: MediaQuery(
        data: MediaQueryData(
          size: const Size(800, 1000),
          disableAnimations: disableAnimations,
        ),
        child: HomeScreen(videoControllerBuilder: controllerBuilder),
      ),
    ),
  );
}

void main() {
  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  testWidgets(
    'starts paused when disableAnimations is true and plays on user toggle',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();
      final controllers = <_FakeVideoPlayerController>[];

      weatherProvider.setStateForTest(
        city: 'San Francisco',
        videoUrl: 'https://example.com/sf.mp4',
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: true,
          controllerBuilder: (uri) {
            final controller = _FakeVideoPlayerController(uri);
            controllers.add(controller);
            return controller;
          },
        ),
      );

      await tester.pumpAndSettle();

      expect(controllers, hasLength(1));
      final controller = controllers.single;
      expect(controller.initializeCalls, 1);
      expect(controller.looping, isTrue);
      expect(controller.volume, 0.0);
      expect(controller.playCalls, 0);
      expect(controller.value.isPlaying, isFalse);

      expect(find.byKey(const Key('btn_play_pause')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('btn_play_pause')),
          matching: find.byIcon(Icons.play_arrow),
        ),
        findsOneWidget,
      );
      expect(find.byType(MediaOverlayActionButton), findsAtLeastNWidgets(2));
      expect(find.byIcon(Icons.pause), findsNothing);
      expect(find.byTooltip('Play background video'), findsOneWidget);

      await tester.tap(find.byTooltip('Play background video'));
      await tester.pumpAndSettle();

      expect(controller.playCalls, 1);
      expect(controller.value.isPlaying, isTrue);
      expect(find.byIcon(Icons.pause), findsOneWidget);
      expect(find.byTooltip('Pause background video'), findsOneWidget);
    },
  );

  testWidgets(
    'autoplays when reduced motion is off and toggles between pause and play',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();
      final controllers = <_FakeVideoPlayerController>[];

      weatherProvider.setStateForTest(
        city: 'Tokyo',
        videoUrl: 'https://example.com/tokyo.mp4',
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: false,
          controllerBuilder: (uri) {
            final controller = _FakeVideoPlayerController(uri);
            controllers.add(controller);
            return controller;
          },
        ),
      );

      await tester.pumpAndSettle();

      expect(controllers, hasLength(1));
      final controller = controllers.single;
      expect(controller.playCalls, 1);
      expect(controller.value.isPlaying, isTrue);
      expect(find.byIcon(Icons.pause), findsOneWidget);
      expect(find.byTooltip('Pause background video'), findsOneWidget);

      // Pause playback
      await tester.tap(find.byTooltip('Pause background video'));
      await tester.pumpAndSettle();

      expect(controller.pauseCalls, 1);
      expect(controller.value.isPlaying, isFalse);
      expect(find.byIcon(Icons.play_arrow), findsOneWidget);
      expect(find.byTooltip('Play background video'), findsOneWidget);

      // Resume playback
      await tester.tap(find.byTooltip('Play background video'));
      await tester.pumpAndSettle();

      expect(controller.playCalls, 2);
      expect(controller.value.isPlaying, isTrue);
      expect(find.byIcon(Icons.pause), findsOneWidget);
      expect(find.byTooltip('Pause background video'), findsOneWidget);
    },
  );

  testWidgets(
    'preserves user pause preference when switching to a new video',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();
      final controllers = <_FakeVideoPlayerController>[];

      weatherProvider.setStateForTest(
        city: 'Arrakis',
        videoUrl: 'https://example.com/arrakis.mp4',
        isPresetLoaded: true,
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: false,
          controllerBuilder: (uri) {
            final controller = _FakeVideoPlayerController(uri);
            controllers.add(controller);
            return controller;
          },
        ),
      );

      await tester.pumpAndSettle();
      expect(controllers, hasLength(1));
      expect(controllers[0].value.isPlaying, isTrue);

      // User explicitly pauses playback
      await tester.tap(find.byTooltip('Pause background video'));
      await tester.pumpAndSettle();
      expect(controllers[0].value.isPlaying, isFalse);

      // Switch to another preset video
      weatherProvider.setStateForTest(
        city: 'Winterfell',
        videoUrl: 'https://example.com/winterfell.mp4',
        isPresetLoaded: true,
      );
      await tester.pumpAndSettle();

      expect(controllers, hasLength(2));
      expect(controllers[0].disposeCalls, 1);
      expect(controllers[1].playCalls, 0);
      expect(controllers[1].value.isPlaying, isFalse);
      expect(find.byIcon(Icons.play_arrow), findsOneWidget);
      expect(find.byTooltip('Play background video'), findsOneWidget);
    },
  );

  testWidgets(
    'keeps play button synchronized when browser blocks autoplay',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();
      final controllers = <_FakeVideoPlayerController>[];

      weatherProvider.setStateForTest(
        city: 'London',
        videoUrl: 'https://example.com/london.mp4',
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: false,
          controllerBuilder: (uri) {
            final controller = _FakeVideoPlayerController(
              uri,
              throwOnAutoplay: true,
            );
            controllers.add(controller);
            return controller;
          },
        ),
      );

      await tester.pumpAndSettle();

      expect(controllers, hasLength(1));
      expect(controllers.single.playCalls, 1);
      expect(controllers.single.value.isPlaying, isFalse);
      expect(find.byIcon(Icons.play_arrow), findsOneWidget);
      expect(find.byTooltip('Play background video'), findsOneWidget);

      // User can manually start playback
      await tester.tap(find.byTooltip('Play background video'));
      await tester.pumpAndSettle();

      expect(controllers.single.playCalls, 2);
      expect(controllers.single.value.isPlaying, isTrue);
      expect(find.byIcon(Icons.pause), findsOneWidget);
    },
  );

  testWidgets(
    'disposes local controller if unmounted while video initialization awaits',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();
      final initCompleter = Completer<void>();
      late _FakeVideoPlayerController createdController;

      weatherProvider.setStateForTest(
        city: 'Paris',
        videoUrl: 'https://example.com/paris.mp4',
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: false,
          controllerBuilder: (uri) {
            createdController = _FakeVideoPlayerController(
              uri,
              initializeCompleter: initCompleter,
            );
            return createdController;
          },
        ),
      );

      // Let post-frame callback start _initializeVideo
      await tester.pump();

      // Unmount HomeScreen before initialize() completes
      await tester.pumpWidget(const SizedBox.shrink());

      // Complete initialize() after unmount
      initCompleter.complete();
      await tester.pumpAndSettle();

      expect(createdController.disposeCalls, 1);
      expect(createdController.playCalls, 0);
    },
  );

  testWidgets(
    'keeps status pill above play/pause button when video is initialized',
    (WidgetTester tester) async {
      final weatherProvider = _FakeWeatherProvider();

      weatherProvider.setStateForTest(
        city: 'Seattle',
        videoUrl: 'https://example.com/seattle.mp4',
        statusMessage: 'Loading...',
      );

      await tester.pumpWidget(
        _buildTestApp(
          weatherProvider: weatherProvider,
          disableAnimations: true,
          controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
        ),
      );

      await tester.pump();
      await tester.pump();

      final statusFinder = find.text('Loading...');
      final buttonFinder = find.byTooltip('Play background video');

      expect(statusFinder, findsOneWidget);
      expect(buttonFinder, findsOneWidget);

      final statusRect = tester.getRect(statusFinder);
      final buttonRect = tester.getRect(buttonFinder);

      // Status pill at bottom: 88 must sit completely above the play/pause button.
      expect(statusRect.bottom, lessThan(buttonRect.top));
    },
  );

  group('Status pill reduced-motion and pause/resume controls', () {
    testWidgets(
      'starts paused under reduced motion and resumes spinner and phrase cycling on tap',
      (WidgetTester tester) async {
        final weatherProvider = _FakeWeatherProvider();
        weatherProvider.setStateForTest(
          city: 'San Francisco',
          statusMessage: 'Animating with Veo 3.1...',
        );

        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: true,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();

        final toggleFinder = find.byKey(
          const Key('btn_status_pill_pause_resume'),
        );
        expect(toggleFinder, findsOneWidget);
        expect(find.byTooltip('Resume status updates'), findsOneWidget);
        expect(
          find.descendant(
            of: toggleFinder,
            matching: find.byIcon(Icons.play_arrow),
          ),
          findsOneWidget,
        );
        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);
        expect(find.byType(CircularProgressIndicator), findsNothing);
        expect(
          find.text('Animating (Veo 3.1)... this may take a minute...'),
          findsOneWidget,
        );

        final toggleSize = tester.getSize(toggleFinder);
        expect(toggleSize.width, greaterThanOrEqualTo(48.0));
        expect(toggleSize.height, greaterThanOrEqualTo(48.0));

        // Phrase must remain frozen while paused under reduced motion.
        await tester.pump(const Duration(seconds: 12));
        expect(
          find.text('Animating (Veo 3.1)... this may take a minute...'),
          findsOneWidget,
        );

        // User resumes status updates.
        await tester.tap(toggleFinder);
        await tester.pump();

        expect(find.byTooltip('Pause status updates'), findsOneWidget);
        expect(
          find.descendant(
            of: toggleFinder,
            matching: find.byIcon(Icons.pause),
          ),
          findsOneWidget,
        );
        expect(find.byType(CircularProgressIndicator), findsOneWidget);
        expect(find.byIcon(Icons.pending_outlined), findsNothing);

        await tester.pump(const Duration(seconds: 4));
        expect(
          find.text(
            'Animating (Veo 3.1)... peeling back the layers of reality...',
          ),
          findsOneWidget,
        );

        await tester.pumpWidget(const SizedBox.shrink());
      },
    );

    testWidgets(
      'pauses mid-cycle without resetting phrase and resumes from the same phrase',
      (WidgetTester tester) async {
        final weatherProvider = _FakeWeatherProvider();
        weatherProvider.setStateForTest(
          city: 'Tokyo',
          statusMessage: 'Animating with Veo 3.1...',
        );

        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: false,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();

        final toggleFinder = find.byKey(
          const Key('btn_status_pill_pause_resume'),
        );
        expect(find.byType(CircularProgressIndicator), findsOneWidget);
        expect(find.byTooltip('Pause status updates'), findsOneWidget);

        // Advance two ticks (8s) -> phrase index 2.
        await tester.pump(const Duration(seconds: 4));
        expect(
          find.text(
            'Animating (Veo 3.1)... peeling back the layers of reality...',
          ),
          findsOneWidget,
        );
        await tester.pump(const Duration(seconds: 4));
        expect(
          find.text('Animating (Veo 3.1)... summoning the banana spirits...'),
          findsOneWidget,
        );

        // Pause cycling.
        await tester.tap(toggleFinder);
        await tester.pump();

        expect(find.byType(CircularProgressIndicator), findsNothing);
        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);
        expect(find.byTooltip('Resume status updates'), findsOneWidget);

        // Phrase stays on index 2 across multiple 4-second intervals.
        await tester.pump(const Duration(seconds: 8));
        expect(
          find.text('Animating (Veo 3.1)... summoning the banana spirits...'),
          findsOneWidget,
        );

        // Resume cycling: continues from phrase index 2 -> next tick is index 3.
        await tester.tap(toggleFinder);
        await tester.pump();

        expect(find.byType(CircularProgressIndicator), findsOneWidget);
        expect(
          find.text('Animating (Veo 3.1)... summoning the banana spirits...'),
          findsOneWidget,
        );

        await tester.pump(const Duration(seconds: 4));
        expect(
          find.text('Animating (Veo 3.1)... rendering atmospheric vibes...'),
          findsOneWidget,
        );

        await tester.pumpWidget(const SizedBox.shrink());
      },
    );

    testWidgets(
      'activates pause and resume via keyboard Enter and Space keys',
      (WidgetTester tester) async {
        final weatherProvider = _FakeWeatherProvider();
        weatherProvider.setStateForTest(
          city: 'Paris',
          statusMessage: 'Animating with Veo 3.1...',
        );

        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: false,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();

        final toggleFinder = find.byKey(
          const Key('btn_status_pill_pause_resume'),
        );
        final iconElement = tester.element(
          find.descendant(of: toggleFinder, matching: find.byType(Icon)),
        );
        final focusNode = Focus.of(iconElement);
        for (int i = 0; i < 10 && !focusNode.hasPrimaryFocus; i++) {
          await tester.sendKeyEvent(LogicalKeyboardKey.tab);
          await tester.pump();
        }
        expect(focusNode.hasPrimaryFocus, isTrue);

        // Press Enter to pause.
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pump();

        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);
        expect(find.byTooltip('Resume status updates'), findsOneWidget);

        // Press Space to resume.
        await tester.sendKeyEvent(LogicalKeyboardKey.space);
        await tester.pump();

        expect(find.byType(CircularProgressIndicator), findsOneWidget);
        expect(find.byTooltip('Pause status updates'), findsOneWidget);

        await tester.pumpWidget(const SizedBox.shrink());
      },
    );

    testWidgets(
      'responds to dynamic reduced-motion changes and resets phrase on status change while preserving user pause',
      (WidgetTester tester) async {
        final weatherProvider = _FakeWeatherProvider();
        weatherProvider.setStateForTest(
          city: 'London',
          statusMessage: 'Animating with Veo 3.1...',
        );

        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: false,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();

        // Advance one tick to phrase index 1.
        await tester.pump(const Duration(seconds: 4));
        expect(
          find.text(
            'Animating (Veo 3.1)... peeling back the layers of reality...',
          ),
          findsOneWidget,
        );

        // Flip system reduced motion ON while _userPaused is null.
        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: true,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();

        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);
        await tester.pump(const Duration(seconds: 8));
        expect(
          find.text(
            'Animating (Veo 3.1)... peeling back the layers of reality...',
          ),
          findsOneWidget,
        );

        // Flip system reduced motion back OFF, then explicitly pause by user.
        await tester.pumpWidget(
          _buildTestApp(
            weatherProvider: weatherProvider,
            disableAnimations: false,
            controllerBuilder: (uri) => _FakeVideoPlayerController(uri),
          ),
        );
        await tester.pump();
        expect(find.byType(CircularProgressIndicator), findsOneWidget);

        await tester.tap(find.byKey(const Key('btn_status_pill_pause_resume')));
        await tester.pump();
        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);

        // Switch away from Animating -> resets phrase index, keeps _userPaused.
        weatherProvider.setStateForTest(
          city: 'London',
          statusMessage: 'Finalizing...',
        );
        await tester.pump();
        expect(find.text('Finalizing...'), findsOneWidget);
        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);

        // Return to Animating -> starts at phrase 0 and remains paused.
        weatherProvider.setStateForTest(
          city: 'London',
          statusMessage: 'Animating with Veo 3.1...',
        );
        await tester.pump();
        expect(
          find.text('Animating (Veo 3.1)... this may take a minute...'),
          findsOneWidget,
        );
        expect(find.byIcon(Icons.pending_outlined), findsOneWidget);
        await tester.pump(const Duration(seconds: 8));
        expect(
          find.text('Animating (Veo 3.1)... this may take a minute...'),
          findsOneWidget,
        );

        await tester.pumpWidget(const SizedBox.shrink());
      },
    );

    testWidgets(
      'keeps status pill pause button above btn_play_pause without overflow on narrow screens',
      (WidgetTester tester) async {
        final weatherProvider = _FakeWeatherProvider();
        weatherProvider.setStateForTest(
          city: 'Seattle',
          videoUrl: 'https://example.com/seattle.mp4',
          statusMessage: 'Animating with Veo 3.1...',
        );

        await tester.pumpWidget(
          MultiProvider(
            providers: [
              ChangeNotifierProvider<WeatherProvider>.value(
                value: weatherProvider,
              ),
              ChangeNotifierProvider<ThemeProvider>(
                create: (_) => ThemeProvider(),
              ),
            ],
            child: MaterialApp(
              home: MediaQuery(
                data: const MediaQueryData(
                  size: Size(360, 640),
                  disableAnimations: true,
                ),
                child: HomeScreen(
                  videoControllerBuilder: (uri) =>
                      _FakeVideoPlayerController(uri),
                ),
              ),
            ),
          ),
        );

        await tester.pump();
        await tester.pump();

        expect(tester.takeException(), isNull);

        final pillButtonFinder = find.byKey(
          const Key('btn_status_pill_pause_resume'),
        );
        final videoPlayPauseFinder = find.byKey(const Key('btn_play_pause'));

        expect(pillButtonFinder, findsOneWidget);
        expect(videoPlayPauseFinder, findsOneWidget);

        final pillButtonRect = tester.getRect(pillButtonFinder);
        final videoPlayPauseRect = tester.getRect(videoPlayPauseFinder);

        expect(pillButtonRect.bottom, lessThan(videoPlayPauseRect.top));

        await tester.pumpWidget(const SizedBox.shrink());
      },
    );
  });
}
