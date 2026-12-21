import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';
import 'package:flutter_test/flutter_test.dart';
import 'package:frontend/models/preset.dart';
import 'package:frontend/providers/weather_provider.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

// Minimal valid 1x1 transparent PNG
const String _validPngBase64 =
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=';

MockClient _sseMockClient(StreamController<List<int>> controller) {
  return MockClient.streaming((request, bodyStream) async {
    return http.StreamedResponse(
      controller.stream,
      200,
      headers: {'content-type': 'text/event-stream'},
    );
  });
}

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
      expect(provider.imageUrl, isNull);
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

  group('WeatherProvider imageBase64 decoding', () {
    test('decodes valid image_base64 once and keeps stable Uint8List reference',
        () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'San Francisco');

      final resultPayload = json.encode({
        'city': 'San Francisco',
        'image_base64': _validPngBase64,
        'last_updated': '2026-01-01T00:00:00Z',
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 1);
      expect(provider.error, isNull);
      expect(provider.isLoading, isFalse);
      expect(provider.imageBytes, isNotNull);
      expect(provider.imageBytes, equals(base64Decode(_validPngBase64)));

      final firstBytesRef = provider.imageBytes;

      // Subsequent status updates should not re-decode image_base64
      controller.add(
        utf8.encode('event: status\ndata: Animating with Veo 3.1...\n\n'),
      );
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 1);
      expect(identical(provider.imageBytes, firstBytesRef), isTrue);

      await controller.close();
      provider.dispose();
    });

    test('handles null image_base64 safely without decoding', () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'Tokyo');

      final resultPayload = json.encode({
        'city': 'Tokyo',
        'image_base64': null,
        'image_url': 'https://example.com/tokyo.png',
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 0);
      expect(provider.error, isNull);
      expect(provider.imageBytes, isNull);
      expect(provider.imageUrl, 'https://example.com/tokyo.png');

      await controller.close();
      provider.dispose();
    });

    test('handles empty image_base64 safely without decoding', () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'Paris');

      final resultPayload = json.encode({
        'city': 'Paris',
        'image_base64': '',
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 0);
      expect(provider.error, isNull);
      expect(provider.imageUrl, isNull);
      expect(provider.imageBytes, isNull);

      await controller.close();
      provider.dispose();
    });

    test('prefers image_url without calling base64Decoder even if image_base64 is present',
        () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'Tokyo');

      final resultPayload = json.encode({
        'city': 'Tokyo, Japan',
        'image_url': 'https://storage.googleapis.com/bucket/image_123.jpg',
        'image_base64': _validPngBase64,
        'last_updated': '2026-12-09T18:00:00Z',
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 0);
      expect(provider.error, isNull);
      expect(provider.isLoading, isFalse);
      expect(provider.imageUrl, 'https://storage.googleapis.com/bucket/image_123.jpg');
      expect(provider.imageBytes, isNull);

      await controller.close();
      provider.dispose();
    });

    test('decodes image_base64 when image_url is empty string', () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'London');

      final resultPayload = json.encode({
        'city': 'London, UK',
        'image_url': '',
        'image_base64': _validPngBase64,
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 1);
      expect(provider.error, isNull);
      expect(provider.imageUrl, isNull);
      expect(provider.imageBytes, equals(base64Decode(_validPngBase64)));

      await controller.close();
      provider.dispose();
    });

    test('catches FormatException from malformed base64 and sets error',
        () async {
      int decodeCalls = 0;
      final controller = StreamController<List<int>>();

      final provider = WeatherProvider(
        clientFactory: () => _sseMockClient(controller),
        base64Decoder: (input) {
          decodeCalls++;
          return base64Decode(input);
        },
      );

      await provider.fetchWeather(city: 'London');

      final resultPayload = json.encode({
        'city': 'London',
        'image_base64': '%%%not-valid-base64!!!',
      });
      controller.add(utf8.encode('event: result\ndata: $resultPayload\n\n'));
      await Future<void>.delayed(Duration.zero);

      expect(decodeCalls, 1);
      expect(provider.imageBytes, isNull);
      expect(provider.error, 'Failed to parse result');
      expect(provider.isLoading, isFalse);

      await controller.close();
      provider.dispose();
    });

    test('clears imageBytes in loadPreset and subsequent fetchWeather',
        () async {
      final controller1 = StreamController<List<int>>();
      final controller2 = StreamController<List<int>>();
      int requestIndex = 0;

      final provider = WeatherProvider(
        clientFactory: () {
          final ctrl = requestIndex == 0 ? controller1 : controller2;
          requestIndex++;
          return _sseMockClient(ctrl);
        },
      );

      await provider.fetchWeather(city: 'Seattle');
      controller1.add(
        utf8.encode(
          'event: result\ndata: ${json.encode({'city': 'Seattle', 'image_base64': _validPngBase64})}\n\n',
        ),
      );
      await Future<void>.delayed(Duration.zero);
      expect(provider.imageBytes, isA<Uint8List>());

      provider.loadPreset(
        Preset(
          id: 'nyc',
          name: 'New York',
          imageUrl: 'https://example.com/nyc.png',
          videoUrl: 'https://example.com/nyc.mp4',
        ),
      );
      expect(provider.imageBytes, isNull);
      expect(provider.imageUrl, 'https://example.com/nyc.png');

      await provider.fetchWeather(city: 'Austin');
      expect(provider.imageBytes, isNull);

      await controller1.close();
      await controller2.close();
      provider.dispose();
    });

    test('parses alt_text from SSE result, loadPreset, and clears on fetchWeather',
        () async {
      final controller1 = StreamController<List<int>>();
      final controller2 = StreamController<List<int>>();
      int requestIndex = 0;

      final provider = WeatherProvider(
        clientFactory: () {
          final ctrl = requestIndex == 0 ? controller1 : controller2;
          requestIndex++;
          return _sseMockClient(ctrl);
        },
      );

      await provider.fetchWeather(city: 'San Francisco');
      controller1.add(
        utf8.encode(
          'event: result\ndata: ${json.encode({
            'city': 'San Francisco',
            'image_base64': _validPngBase64,
            'alt_text': 'Foggy 59°F in San Francisco with the miniature Golden Gate Bridge.',
          })}\n\n',
        ),
      );
      await Future<void>.delayed(Duration.zero);
      expect(
        provider.altText,
        'Foggy 59°F in San Francisco with the miniature Golden Gate Bridge.',
      );

      provider.loadPreset(
        Preset(
          id: 'arrakis',
          name: 'Arrakis',
          imageUrl: 'https://example.com/arrakis.png',
          videoUrl: 'https://example.com/arrakis.mp4',
          altText: 'Scorching desert winds across miniature Arrakis dunes.',
        ),
      );
      expect(
        provider.altText,
        'Scorching desert winds across miniature Arrakis dunes.',
      );

      // Starting a new weather fetch clears previous altText.
      await provider.fetchWeather(city: 'Tokyo');
      expect(provider.altText, isNull);

      // Result without alt_text leaves altText null for fallback labeling.
      controller2.add(
        utf8.encode(
          'event: result\ndata: ${json.encode({
            'city': 'Tokyo',
            'image_base64': _validPngBase64,
          })}\n\n',
        ),
      );
      await Future<void>.delayed(Duration.zero);
      expect(provider.altText, isNull);

      await controller1.close();
      await controller2.close();
      provider.dispose();
    });
  });
}
