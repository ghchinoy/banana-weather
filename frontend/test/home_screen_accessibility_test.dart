import 'package:material_ui/material_ui.dart';
import 'package:flutter/semantics.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:provider/provider.dart';

import 'package:frontend/models/preset.dart';
import 'package:frontend/providers/theme_provider.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:frontend/screens/home_screen.dart';
import 'package:frontend/widgets/accessible_icon_button.dart';
import 'package:frontend/widgets/accessible_overlay_action_button.dart';

class _FakeWeatherProvider extends WeatherProvider {
  _FakeWeatherProvider({
    String? city,
    bool isLoading = false,
    bool isPresetLoaded = false,
    String? videoUrl,
    String? error,
    String? statusMessage,
    DateTime? lastUpdated,
  })  : _city = city,
        _isLoading = isLoading,
        _isPresetLoaded = isPresetLoaded,
        _videoUrl = videoUrl,
        _error = error,
        _statusMessage = statusMessage,
        _lastUpdated = lastUpdated;

  final String? _city;
  final bool _isLoading;
  final bool _isPresetLoaded;
  final String? _videoUrl;
  String? _error;
  final String? _statusMessage;
  final DateTime? _lastUpdated;

  String? lastFetchedCity;

  @override
  String? get city => _city;

  @override
  String? get imageBase64 => null;

  @override
  String? get imageUrl => null;

  @override
  bool get isLoading => _isLoading;

  @override
  String? get error => _error;

  @override
  String? get statusMessage => _statusMessage;

  @override
  String? get videoUrl => _videoUrl;

  @override
  List<Preset> get presets => const [];

  @override
  bool get isPresetLoaded => _isPresetLoaded;

  @override
  DateTime? get lastUpdated => _lastUpdated;

  @override
  Future<void> fetchCurrentLocation() async {}

  @override
  Future<void> fetchPresets() async {}

  @override
  Future<void> fetchWeather({String? city, double? lat, double? lng}) async {
    lastFetchedCity = city;
  }

  @override
  void clearError() {
    _error = null;
    notifyListeners();
  }
}

Widget _buildTestApp({
  required WeatherProvider weatherProvider,
  ThemeProvider? themeProvider,
}) {
  final effectiveThemeProvider = themeProvider ?? ThemeProvider();
  return MultiProvider(
    providers: [
      ChangeNotifierProvider<WeatherProvider>.value(value: weatherProvider),
      ChangeNotifierProvider<ThemeProvider>.value(value: effectiveThemeProvider),
    ],
    child: Consumer<ThemeProvider>(
      builder: (context, theme, _) {
        return MaterialApp(
          theme: theme.lightTheme,
          darkTheme: theme.darkTheme,
          themeMode: theme.themeMode,
          home: const HomeScreen(),
        );
      },
    ),
  );
}

void _expectAccessibleButton(WidgetTester tester, String expectedLabel) {
  final tooltipFinder = find.byTooltip(expectedLabel);
  expect(tooltipFinder, findsOneWidget);

  final buttonFinder = find.ancestor(
    of: tooltipFinder,
    matching: find.byWidgetPredicate(
      (widget) =>
          widget is AccessibleIconButton ||
          widget is AccessibleOverlayActionButton,
    ),
  );
  expect(buttonFinder, findsOneWidget);

  final semanticsData = tester.getSemantics(buttonFinder).getSemanticsData();
  expect(
    semanticsData.flagsCollection.isButton,
    isTrue,
    reason: 'Expected "$expectedLabel" to expose button semantic role.',
  );
  expect(
    semanticsData.tooltip,
    expectedLabel,
    reason: 'Expected "$expectedLabel" tooltip to be exposed in semantics.',
  );
  expect(
    semanticsData.label,
    isEmpty,
    reason:
        'Expected no duplicate Semantics label alongside tooltip for "$expectedLabel".',
  );
  expect(
    semanticsData.hasAction(SemanticsAction.tap),
    isTrue,
    reason: 'Expected "$expectedLabel" to have tap semantic action.',
  );
}

void main() {
  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  group('Shared accessible button assertions', () {
    test('AccessibleIconButton rejects empty or whitespace-only labels', () {
      expect(
        () => AccessibleIconButton(
          icon: const Icon(Icons.close),
          label: '',
          onPressed: () {},
        ),
        throwsAssertionError,
      );
      expect(
        () => AccessibleIconButton(
          icon: const Icon(Icons.close),
          label: '   ',
          onPressed: () {},
        ),
        throwsAssertionError,
      );
    });

    test(
      'AccessibleOverlayActionButton rejects empty or whitespace-only labels',
      () {
        expect(
          () => AccessibleOverlayActionButton(
            icon: Icons.refresh,
            label: '',
            onPressed: () {},
          ),
          throwsAssertionError,
        );
        expect(
          () => AccessibleOverlayActionButton(
            icon: Icons.refresh,
            label: '   ',
            onPressed: () {},
          ),
          throwsAssertionError,
        );
      },
    );
  });

  group('HomeScreen accessibility', () {
    testWidgets(
      'loaded state exposes accessible names and button roles for theme, regenerate, and download controls',
      (WidgetTester tester) async {
        final semanticsHandle = tester.ensureSemantics();
        try {
          final weatherProvider = _FakeWeatherProvider(
            city: 'San Francisco',
            isLoading: false,
            isPresetLoaded: false,
            videoUrl: 'gs://banana-weather/sample.mp4',
          );

          await tester.pumpWidget(_buildTestApp(weatherProvider: weatherProvider));
          await tester.pumpAndSettle();

          _expectAccessibleButton(tester, 'Switch to light theme');
          _expectAccessibleButton(tester, 'Regenerate weather animation');
          _expectAccessibleButton(tester, 'Download weather video');

          // Verify regenerate button invokes fetchWeather for the active city.
          await tester.tap(find.byTooltip('Regenerate weather animation'));
          await tester.pump();
          expect(weatherProvider.lastFetchedCity, 'San Francisco');
        } finally {
          semanticsHandle.dispose();
        }
      },
    );

    testWidgets(
      'toggling theme updates theme button accessible name between light and dark',
      (WidgetTester tester) async {
        final semanticsHandle = tester.ensureSemantics();
        try {
          final weatherProvider = _FakeWeatherProvider(city: 'Tokyo');
          final themeProvider = ThemeProvider();

          await tester.pumpWidget(
            _buildTestApp(
              weatherProvider: weatherProvider,
              themeProvider: themeProvider,
            ),
          );
          await tester.pumpAndSettle();

          // Default theme is dark, so button offers switching to light theme.
          _expectAccessibleButton(tester, 'Switch to light theme');

          await tester.tap(find.byTooltip('Switch to light theme'));
          await tester.pumpAndSettle();

          expect(find.byTooltip('Switch to light theme'), findsNothing);
          _expectAccessibleButton(tester, 'Switch to dark theme');

          await tester.tap(find.byTooltip('Switch to dark theme'));
          await tester.pumpAndSettle();

          expect(find.byTooltip('Switch to dark theme'), findsNothing);
          _expectAccessibleButton(tester, 'Switch to light theme');
        } finally {
          semanticsHandle.dispose();
        }
      },
    );

    testWidgets(
      'error state exposes accessible name for dismiss button and clears error on tap',
      (WidgetTester tester) async {
        final semanticsHandle = tester.ensureSemantics();
        try {
          final weatherProvider = _FakeWeatherProvider(
            error: 'Failed to connect: 500',
          );

          await tester.pumpWidget(_buildTestApp(weatherProvider: weatherProvider));
          await tester.pumpAndSettle();

          expect(find.text('Failed to connect: 500'), findsOneWidget);
          _expectAccessibleButton(tester, 'Dismiss error message');

          await tester.tap(find.byTooltip('Dismiss error message'));
          await tester.pumpAndSettle();

          expect(weatherProvider.error, isNull);
          expect(find.text('Failed to connect: 500'), findsNothing);
          expect(find.byTooltip('Dismiss error message'), findsNothing);
        } finally {
          semanticsHandle.dispose();
        }
      },
    );
  });
}
