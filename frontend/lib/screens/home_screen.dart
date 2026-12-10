import 'dart:async';
import 'package:material_ui/material_ui.dart';
import 'package:provider/provider.dart';
import 'package:google_fonts/google_fonts.dart';
import 'package:video_player/video_player.dart';
import '../providers/weather_provider.dart';
import '../providers/theme_provider.dart';
import '../widgets/accessible_icon_button.dart';
import '../widgets/media_overlay_action_button.dart';
import '../widgets/preset_drawer.dart';
import '../utils/download_helper.dart';

class HomeScreen extends StatefulWidget {
  const HomeScreen({super.key});

  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> {
  VideoPlayerController? _videoController;
  String? _currentVideoUrl;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) async {
      await Provider.of<WeatherProvider>(context, listen: false).fetchCurrentLocation();
    });
  }

  @override
  void dispose() {
    _disposeVideo();
    super.dispose();
  }

  Future<void> _initializeVideo(String url) async {
    // Hack: If URL is gs://, we can't play it.
    if (!url.startsWith('http')) return;

    // Dispose previous controller if any
    _videoController?.dispose();
    _videoController = null;
    _currentVideoUrl = url;

    final controller = VideoPlayerController.networkUrl(Uri.parse(url));

    try {
      await controller.initialize();
      if (!mounted || _currentVideoUrl != url) {
        await controller.dispose();
        return;
      }
      await controller.setVolume(0.0); // Mute to allow auto-play on web
      await controller.setLooping(true);
      await controller.play();
      if (mounted && _currentVideoUrl == url) {
        setState(() {
          _videoController = controller;
        });
      } else {
        await controller.dispose();
      }
    } catch (e) {
      await controller.dispose();
      debugPrint("Video initialization failed: $e");
    }
  }

  void _disposeVideo() {
    _videoController?.dispose();
    _videoController = null;
    _currentVideoUrl = null;
  }

  @override
  Widget build(BuildContext context) {
    final weatherProvider = Provider.of<WeatherProvider>(context);
    final themeProvider = Provider.of<ThemeProvider>(context);
    final colorScheme = Theme.of(context).colorScheme;

    // Check for video update
    if (weatherProvider.videoUrl == null && _videoController != null) {
       _disposeVideo();
    }
    if (weatherProvider.videoUrl != null && weatherProvider.videoUrl != _currentVideoUrl) {
      _currentVideoUrl = weatherProvider.videoUrl;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        _initializeVideo(weatherProvider.videoUrl!);
      });
    }

    return Scaffold(
      appBar: AppBar(
        centerTitle: true,
        title: Text(
          "Banana Weather 🍌🌤️",
          style: GoogleFonts.lato(
            fontWeight: FontWeight.bold,
            fontSize: 24,
          ),
        ),
        bottom: null,
        actions: [
          AccessibleIconButton(
            label: themeProvider.isDarkMode
                ? 'Switch to light theme'
                : 'Switch to dark theme',
            icon: Icon(
              themeProvider.isDarkMode ? Icons.light_mode : Icons.dark_mode,
            ),
            onPressed: () {
              themeProvider.toggleTheme();
            },
          ),
        ],
      ),
      drawer: const PresetDrawer(),
      body: Center(
        child: AspectRatio(
          aspectRatio: 9 / 16,
          child: Container(
            decoration: BoxDecoration(
              color: Colors.black,
              borderRadius: BorderRadius.circular(16),
              boxShadow: [
                BoxShadow(
                  color: Colors.black.withValues(alpha: 0.5),
                  blurRadius: 20,
                  spreadRadius: 5,
                ),
              ],
            ),
            clipBehavior: Clip.hardEdge,
            child: Stack(
              children: [
                // Image Layer
                if (weatherProvider.imageBytes != null)
                  Positioned.fill(
                    child: Image.memory(
                      weatherProvider.imageBytes!,
                      fit: BoxFit.cover,
                    ),
                  )
                else if (weatherProvider.imageUrl != null)
                  Positioned.fill(
                    child: Image.network(
                      weatherProvider.imageUrl!,
                      fit: BoxFit.cover,
                    ),
                  )
                else
                  Positioned.fill(
                    child: Image.asset(
                      'assets/images/placeholder_vertical.png',
                      fit: BoxFit.cover,
                    ),
                  ),

                // Video Layer
                if (_videoController != null && _videoController!.value.isInitialized)
                  Positioned.fill(
                    child: FittedBox(
                      fit: BoxFit.cover,
                      child: SizedBox(
                        width: _videoController!.value.size.width,
                        height: _videoController!.value.size.height,
                        child: VideoPlayer(_videoController!),
                      ),
                    ),
                  ),

                // Unified Status Pill
                if (weatherProvider.isLoading || weatherProvider.statusMessage != null)
                  Positioned(
                    bottom: 88,
                    left: 0,
                    right: 0,
                    child: _StatusPill(
                      statusMessage: weatherProvider.statusMessage,
                    ),
                  ),

                // Regenerate Button (Bottom Right)
                if (!weatherProvider.isLoading && weatherProvider.city != null && !weatherProvider.isPresetLoaded)
                  Positioned(
                    bottom: 30,
                    right: 20,
                    child: MediaOverlayActionButton(
                      key: const Key('btn_regenerate'),
                      icon: Icons.refresh,
                      tooltip: 'Regenerate weather art',
                      onPressed: () {
                        weatherProvider.fetchWeather(city: weatherProvider.city!);
                      },
                    ),
                  ),

                // Download Button (Bottom Left)
                if (weatherProvider.videoUrl != null)
                  Positioned(
                    bottom: 30,
                    left: 20,
                    child: MediaOverlayActionButton(
                      key: const Key('btn_download'),
                      icon: Icons.download,
                      tooltip: 'Download weather video',
                      onPressed: () async {
                        final city = weatherProvider.city?.replaceAll(' ', '_') ?? "banana_weather";

                        // Use creation date or fallback to now
                        final dt = weatherProvider.lastUpdated ?? DateTime.now();
                        final date = dt.toIso8601String().substring(0, 10); // YYYY-MM-DD

                        final filename = "${city}_$date.mp4";
                        final screenWidth = MediaQuery.sizeOf(context).width;
                        final snackWidth = screenWidth > 440 ? 400.0 : null;
                        final messenger = ScaffoldMessenger.of(context);

                        messenger.showSnackBar(
                          SnackBar(
                            content: Text("Downloading $filename..."),
                            duration: const Duration(seconds: 2),
                            width: snackWidth,
                          ),
                        );

                        try {
                          await downloadFile(weatherProvider.videoUrl!, filename);
                        } catch (_) {
                          if (context.mounted) {
                            messenger.showSnackBar(
                              SnackBar(
                                content: Text(
                                  "Failed to download video. Please try again.",
                                  style: TextStyle(
                                    color: colorScheme.onErrorContainer,
                                  ),
                                ),
                                duration: const Duration(seconds: 3),
                                backgroundColor: colorScheme.errorContainer,
                                width: snackWidth,
                              ),
                            );
                          }
                        }
                      },
                    ),
                  ),

                // Error Message
                if (weatherProvider.error != null)
                  Positioned(
                    top: 10,
                    left: 20,
                    right: 20,
                    child: Container(
                      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                      decoration: BoxDecoration(
                        color: colorScheme.errorContainer,
                        borderRadius: BorderRadius.circular(8),
                      ),
                      child: Row(
                        children: [
                          Expanded(
                            child: Text(
                              weatherProvider.error!,
                              style: TextStyle(color: colorScheme.onErrorContainer),
                              textAlign: TextAlign.center,
                            ),
                          ),
                          AccessibleIconButton(
                            label: 'Dismiss error message',
                            icon: Icon(Icons.close, color: colorScheme.onErrorContainer, size: 20),
                            onPressed: () {
                              weatherProvider.clearError();
                            },
                          ),
                        ],
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _StatusPill extends StatefulWidget {
  final String? statusMessage;

  const _StatusPill({required this.statusMessage});

  @override
  State<_StatusPill> createState() => _StatusPillState();
}

class _StatusPillState extends State<_StatusPill> {
  static const List<String> _loadingPhrases = [
    "this may take a minute...",
    "peeling back the layers of reality...",
    "summoning the banana spirits...",
    "rendering atmospheric vibes...",
    "teaching pixels to dance...",
    "consulting the cloud oracles...",
  ];

  Timer? _statusTimer;
  String _currentPhrase = _loadingPhrases[0];

  bool get _isAnimating =>
      widget.statusMessage != null &&
      widget.statusMessage!.contains("Animating");

  @override
  void initState() {
    super.initState();
    if (_isAnimating) {
      _startCycling();
    }
  }

  @override
  void didUpdateWidget(covariant _StatusPill oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (_isAnimating) {
      _startCycling();
    } else {
      _stopCycling();
    }
  }

  void _startCycling() {
    if (_statusTimer != null && _statusTimer!.isActive) return;
    _statusTimer = Timer.periodic(const Duration(seconds: 4), (timer) {
      if (mounted) {
        setState(() {
          _currentPhrase = _loadingPhrases[timer.tick % _loadingPhrases.length];
        });
      }
    });
  }

  void _stopCycling() {
    _statusTimer?.cancel();
    _statusTimer = null;
    _currentPhrase = _loadingPhrases[0];
  }

  @override
  void dispose() {
    _stopCycling();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        decoration: BoxDecoration(
          color: Colors.black.withValues(alpha: 0.6),
          borderRadius: BorderRadius.circular(20),
          border: Border.all(color: Colors.white10),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            const SizedBox(
              width: 16,
              height: 16,
              child: CircularProgressIndicator(
                color: Colors.yellowAccent,
                strokeWidth: 2,
              ),
            ),
            const SizedBox(width: 10),
            Text(
              _isAnimating
                  ? "Animating (Veo 3.1)... $_currentPhrase"
                  : (widget.statusMessage ?? "Loading..."),
              style: GoogleFonts.lato(
                color: Colors.white,
                fontSize: 12,
                fontWeight: FontWeight.w500,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
