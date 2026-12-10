import 'dart:async';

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
}
