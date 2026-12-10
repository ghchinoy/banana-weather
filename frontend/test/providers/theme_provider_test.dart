import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/providers/theme_provider.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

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
  });
}
