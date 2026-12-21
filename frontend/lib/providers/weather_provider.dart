import 'dart:async';
import 'dart:convert';
import 'package:flutter/foundation.dart';
import 'package:http/http.dart' as http;
import 'package:geolocator/geolocator.dart';
import '../models/preset.dart';

class WeatherProvider with ChangeNotifier {
  final http.Client Function() _clientFactory;
  final Uint8List Function(String) _base64Decoder;

  WeatherProvider({
    http.Client Function()? clientFactory,
    Uint8List Function(String)? base64Decoder,
  })  : _clientFactory = clientFactory ?? http.Client.new,
        _base64Decoder = base64Decoder ?? base64Decode;

  String? _city;
  Uint8List? _imageBytes;
  String? _imageUrl; // For presets and GCS-backed generated images
  String? _altText;
  bool _isLoading = false;
  String? _error;
  String? _statusMessage;
  String? _videoUrl;
  List<Preset> _presets = [];
  bool _isPresetLoaded = false;
  DateTime? _lastUpdated;
  StreamSubscription<String>? _streamSub;
  http.Client? _activeClient;

  String? get city => _city;
  Uint8List? get imageBytes => _imageBytes;
  String? get imageUrl => _imageUrl;
  String? get altText => _altText;
  bool get isLoading => _isLoading;
  String? get error => _error;
  String? get statusMessage => _statusMessage;
  String? get videoUrl => _videoUrl;
  List<Preset> get presets => _presets;
  bool get isPresetLoaded => _isPresetLoaded;
  DateTime? get lastUpdated => _lastUpdated;

  void _cancelActiveStream() {
    _streamSub?.cancel();
    _streamSub = null;
    _activeClient?.close();
    _activeClient = null;
  }

  @override
  void dispose() {
    _cancelActiveStream();
    super.dispose();
  }

  void clearError() {
    _error = null;
    notifyListeners();
  }

  void loadPreset(Preset p) {
    _cancelActiveStream();
    _city = p.name;
    _imageUrl = p.imageUrl;
    _videoUrl = p.videoUrl;
    _altText = p.altText;
    _lastUpdated = p.lastUpdated;
    _imageBytes = null; // Clear fallback generated image bytes
    _isLoading = false;
    _error = null;
    _statusMessage = null;
    _isPresetLoaded = true;
    notifyListeners();
  }

  Future<void> fetchPresets() async {
    final client = _clientFactory();
    try {
      final String baseUrl = kDebugMode ? 'http://localhost:8080' : '';
      final response = await client.get(Uri.parse('$baseUrl/api/presets'));
      if (response.statusCode == 200) {
        final List<dynamic> data = json.decode(response.body);
        _presets = data.map((json) => Preset.fromJson(json)).toList();
        notifyListeners();
      }
    } catch (e) {
      debugPrint("Failed to fetch presets: $e");
    } finally {
      client.close();
    }
  }

  Future<void> fetchCurrentLocation() async {
    try {
      bool serviceEnabled;
      LocationPermission permission;

      serviceEnabled = await Geolocator.isLocationServiceEnabled();
      if (!serviceEnabled) {
        await fetchWeather(city: 'San Francisco');
        return;
      }

      permission = await Geolocator.checkPermission();
      if (permission == LocationPermission.denied) {
        permission = await Geolocator.requestPermission();
        if (permission == LocationPermission.denied) {
          await fetchWeather(city: 'San Francisco');
          return;
        }
      }
      
      if (permission == LocationPermission.deniedForever) {
        await fetchWeather(city: 'San Francisco');
        return;
      } 

      Position position = await Geolocator.getCurrentPosition();
      await fetchWeather(lat: position.latitude, lng: position.longitude);
    } catch (e) {
       await fetchWeather(city: 'San Francisco');
    }
  }

  Future<void> fetchWeather({String? city, double? lat, double? lng}) async {
    _cancelActiveStream();
    _isLoading = true;
    _error = null;
    _statusMessage = "Connecting...";
    _videoUrl = null;
    _imageUrl = null; // Clear preset image
    _altText = null;
    _imageBytes = null;
    _isPresetLoaded = false;
    notifyListeners();

    try {
      final String baseUrl = kDebugMode ? 'http://localhost:8080' : '';

      final Uri uri;
      if (lat != null && lng != null) {
        uri = Uri.parse('$baseUrl/api/weather?lat=$lat&lng=$lng');
      } else if (city != null && city.isNotEmpty) {
        final encodedCity = Uri.encodeQueryComponent(city);
        uri = Uri.parse('$baseUrl/api/weather?city=$encodedCity');
      } else {
        uri = Uri.parse('$baseUrl/api/weather?city=San%20Francisco');
      }
      
      final request = http.Request('GET', uri);
      request.headers['Accept'] = 'text/event-stream';

      final client = _clientFactory();
      _activeClient = client;
      final response = await client.send(request);

      if (response.statusCode != 200) {
        _error = 'Failed to connect: ${response.statusCode}';
        _isLoading = false;
        _cancelActiveStream();
        notifyListeners();
        return;
      }

      String currentEvent = '';

      _streamSub = response.stream
          .transform(const Utf8Decoder())
          .transform(const LineSplitter())
          .listen(
        (line) {
          if (line.startsWith('event:')) {
            currentEvent = line.substring(6).trim();
          } else if (line.startsWith('data:')) {
            final data = line.substring(5).trim();
            _handleEvent(currentEvent, data);
          }
        },
        onError: (e) {
          _error = 'Stream error: $e';
          _isLoading = false;
          _cancelActiveStream();
          notifyListeners();
        },
        onDone: () {
          if (_isLoading) {
            _isLoading = false;
            _statusMessage = null;
            notifyListeners();
          }
          _cancelActiveStream();
        },
      );

    } catch (e) {
      _error = 'Error: $e';
      _isLoading = false;
      _cancelActiveStream();
      notifyListeners();
    }
  }

  void _handleEvent(String event, String data) {
    switch (event) {
      case 'status':
        _statusMessage = data;
        notifyListeners();
        break;
      case 'error':
        _error = data;
        _isLoading = false;
        _statusMessage = null;
        notifyListeners();
        break;
      case 'result':
        try {
          final jsonData = json.decode(data);
          final rawImageUrl = jsonData['image_url'];
          final String? imageUrl =
              (rawImageUrl is String && rawImageUrl.isNotEmpty)
                  ? rawImageUrl
                  : null;
          final rawImageBase64 = jsonData['image_base64'];
          final Uint8List? decodedBytes =
              (imageUrl == null &&
                      rawImageBase64 is String &&
                      rawImageBase64.isNotEmpty)
                  ? _base64Decoder(rawImageBase64)
                  : null;
          _city = jsonData['city'];
          _imageUrl = imageUrl;
          _imageBytes = decodedBytes;
          final rawAltText = jsonData['alt_text'] as String?;
          final trimmedAltText = rawAltText?.trim();
          _altText = (trimmedAltText != null && trimmedAltText.isNotEmpty)
              ? trimmedAltText
              : null;
          if (jsonData['last_updated'] != null) {
            _lastUpdated = DateTime.parse(jsonData['last_updated']);
          } else {
            _lastUpdated = DateTime.now();
          }

          _isLoading = false;
          _statusMessage = null;
          notifyListeners();
        } catch (e) {
          _imageUrl = null;
          _imageBytes = null;
          _altText = null;
          _error = "Failed to parse result";
          _isLoading = false;
          notifyListeners();
        }
        break;
      case 'video':
        _videoUrl = data;
        // If we receive a video, we are effectively "done" with the heavy lifting for this session
        _statusMessage = null; 
        notifyListeners();
        break;
    }
  }
}
