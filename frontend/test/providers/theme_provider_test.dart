import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/providers/theme_provider.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:material_ui/material_ui.dart';

import '../contrast_utils.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  setUpAll(() {
    GoogleFonts.config.allowRuntimeFetching = false;
  });

  group('ThemeProvider', () {
    test('defaults to dark mode and toggles between light and dark', () {
      final provider = ThemeProvider();
      int notifications = 0;
      provider.addListener(() => notifications++);

      expect(provider.themeMode, ThemeMode.dark);
      expect(provider.isDarkMode, isTrue);

      provider.toggleTheme();
      expect(provider.themeMode, ThemeMode.light);
      expect(provider.isDarkMode, isFalse);
      expect(notifications, 1);

      provider.toggleTheme();
      expect(provider.themeMode, ThemeMode.dark);
      expect(provider.isDarkMode, isTrue);
      expect(notifications, 2);
    });

    test('lightTheme and darkTheme define accessible floating M3 snackBarTheme',
        () {
      final provider = ThemeProvider();
      for (final theme in [provider.lightTheme, provider.darkTheme]) {
        final snack = theme.snackBarTheme;
        expect(snack.behavior, SnackBarBehavior.floating);
        expect(snack.backgroundColor, theme.colorScheme.inverseSurface);
        expect(snack.contentTextStyle?.color, theme.colorScheme.onInverseSurface);
        expect(snack.actionTextColor, theme.colorScheme.inversePrimary);

        final ratio = contrastRatio(
          snack.contentTextStyle!.color!,
          snack.backgroundColor!,
        );
        expect(ratio, greaterThanOrEqualTo(4.5));
      }
    });
  });
}
