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

void main() {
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
      expect(provider.imageBytes, isNull);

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

      // loadPreset clears imageBytes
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

      // Re-populate then verify fetchWeather clears imageBytes immediately
      await provider.fetchWeather(city: 'Austin');
      expect(provider.imageBytes, isNull);

      await controller1.close();
      await controller2.close();
      provider.dispose();
    });
  });
}
