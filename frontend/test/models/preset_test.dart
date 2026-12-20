import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/models/preset.dart';

void main() {
  group('Preset.fromJson', () {
    test('parses all fields including ISO-8601 last_updated', () {
      final preset = Preset.fromJson({
        'id': 'arrakis',
        'name': 'Arrakis',
        'category': 'Sci-Fi',
        'image_url': 'https://storage.googleapis.com/bucket/arrakis.png',
        'video_url': 'https://storage.googleapis.com/bucket/arrakis.mp4',
        'last_updated': '2026-12-09T12:00:00Z',
      });

      expect(preset.id, 'arrakis');
      expect(preset.name, 'Arrakis');
      expect(preset.category, 'Sci-Fi');
      expect(preset.imageUrl, 'https://storage.googleapis.com/bucket/arrakis.png');
      expect(preset.videoUrl, 'https://storage.googleapis.com/bucket/arrakis.mp4');
      expect(preset.lastUpdated, DateTime.utc(2026, 12, 9, 12, 0, 0));
    });

    test('allows null optional category and last_updated', () {
      final preset = Preset.fromJson({
        'id': 'sf',
        'name': 'San Francisco',
        'category': null,
        'image_url': 'https://example.com/sf.png',
        'video_url': 'https://example.com/sf.mp4',
        'last_updated': null,
      });

      expect(preset.category, isNull);
      expect(preset.lastUpdated, isNull);
      expect(preset.altText, isNull);
    });

    test('parses optional alt_text and normalizes blank values to null', () {
      final withAlt = Preset.fromJson({
        'id': 'tokyo',
        'name': 'Tokyo',
        'image_url': 'https://example.com/tokyo.png',
        'video_url': 'https://example.com/tokyo.mp4',
        'alt_text': '  Clear 68°F skies over miniature Tokyo Tower.  ',
      });
      expect(withAlt.altText, 'Clear 68°F skies over miniature Tokyo Tower.');

      final withBlankAlt = Preset.fromJson({
        'id': 'paris',
        'name': 'Paris',
        'image_url': 'https://example.com/paris.png',
        'video_url': 'https://example.com/paris.mp4',
        'alt_text': '   ',
      });
      expect(withBlankAlt.altText, isNull);
    });
  });
}
