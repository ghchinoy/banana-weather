import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';
import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/models/preset.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:http/http.dart' as http;

class _FakeHttpClient extends http.BaseClient {
  _FakeHttpClient(this._handler);

  final Future<http.StreamedResponse> Function(http.BaseRequest request) _handler;
  bool closed = false;

  @override
  Future<http.StreamedResponse> send(http.BaseRequest request) => _handler(request);

  @override
  void close() {
    closed = true;
    super.close();
  }
}

void main() {
  group('WeatherProvider', () {
    test('streams status, result (with decoded imageBytes), and video events', () async {
      final sampleBytes = Uint8List.fromList([137, 80, 78, 71]);
      final sampleBase64 = base64Encode(sampleBytes);
      final ssePayload = [
        'event: status\n',
        'data: Identifying location...\n\n',
        'event: result\n',
        'data: ${jsonEncode({
          'city': 'Tokyo, Japan',
          'image_base64': sampleBase64,
          'last_updated': '2026-12-09T18:00:00Z',
        })}\n\n',
        'event: video\n',
        'data: https://storage.googleapis.com/bucket/tokyo.mp4\n\n',
      ].join();

      Uri? requestedUri;
      final provider = WeatherProvider(
        clientFactory: () => _FakeHttpClient((req) async {
          requestedUri = req.url;
          return http.StreamedResponse(
            Stream.value(utf8.encode(ssePayload)),
            200,
          );
        }),
      );

      await provider.fetchWeather(city: 'Tokyo');
      // Wait for stream events to flush.
      await Future<void>.delayed(const Duration(milliseconds: 20));

      expect(requestedUri?.path, '/api/weather');
      expect(requestedUri?.queryParameters['city'], 'Tokyo');
      expect(provider.city, 'Tokyo, Japan');
      expect(provider.imageBase64, sampleBase64);
      expect(provider.imageBytes, sampleBytes);
      expect(provider.videoUrl, 'https://storage.googleapis.com/bucket/tokyo.mp4');
      expect(provider.isLoading, isFalse);
      expect(provider.statusMessage, isNull);
      expect(provider.error, isNull);

      provider.dispose();
    });

    test('surfaces server error event and clears loading state', () async {
      const ssePayload = 'event: error\ndata: Failed to find city.\n\n';
      final provider = WeatherProvider(
        clientFactory: () => _FakeHttpClient((_) async {
          return http.StreamedResponse(
            Stream.value(utf8.encode(ssePayload)),
            200,
          );
        }),
      );

      await provider.fetchWeather(city: 'Nowhere');
      await Future<void>.delayed(const Duration(milliseconds: 20));

      expect(provider.error, 'Failed to find city.');
      expect(provider.isLoading, isFalse);
      expect(provider.statusMessage, isNull);

      provider.clearError();
      expect(provider.error, isNull);
      provider.dispose();
    });

    test('handles non-200 HTTP status from weather endpoint', () async {
      final provider = WeatherProvider(
        clientFactory: () => _FakeHttpClient((_) async {
          return http.StreamedResponse(const Stream.empty(), 503);
        }),
      );

      await provider.fetchWeather(city: 'Paris');

      expect(provider.error, 'Failed to connect: 503');
      expect(provider.isLoading, isFalse);
      provider.dispose();
    });

    test('loadPreset sets preset state and clears generated image bytes', () {
      final provider = WeatherProvider();
      final preset = Preset(
        id: 'arrakis',
        name: 'Arrakis',
        category: 'Sci-Fi',
        imageUrl: 'https://example.com/arrakis.png',
        videoUrl: 'https://example.com/arrakis.mp4',
        lastUpdated: DateTime.utc(2026, 12, 1),
      );

      provider.loadPreset(preset);

      expect(provider.city, 'Arrakis');
      expect(provider.imageUrl, 'https://example.com/arrakis.png');
      expect(provider.videoUrl, 'https://example.com/arrakis.mp4');
      expect(provider.imageBase64, isNull);
      expect(provider.imageBytes, isNull);
      expect(provider.isPresetLoaded, isTrue);
      expect(provider.isLoading, isFalse);
      provider.dispose();
    });

    test('fetchPresets parses preset list from /api/presets', () async {
      final body = jsonEncode([
        {
          'id': 'london',
          'name': 'London',
          'category': 'Real World',
          'image_url': 'https://example.com/london.png',
          'video_url': 'https://example.com/london.mp4',
          'last_updated': '2026-12-09T10:00:00Z',
        },
      ]);

      final provider = WeatherProvider(
        clientFactory: () => _FakeHttpClient((_) async {
          return http.StreamedResponse(Stream.value(utf8.encode(body)), 200);
        }),
      );

      await provider.fetchPresets();

      expect(provider.presets, hasLength(1));
      expect(provider.presets.first.id, 'london');
      expect(provider.presets.first.name, 'London');
      provider.dispose();
    });
  });
}
