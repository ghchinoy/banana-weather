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
import '../widgets/weather_media_view.dart';
import '../utils/download_helper.dart';

class HomeScreen extends StatefulWidget {
  const HomeScreen({
    super.key,
    @visibleForTesting this.videoControllerBuilder,
  });

  final VideoPlayerController Function(Uri url)? videoControllerBuilder;

  @override
  State<HomeScreen> createState() => _HomeScreenState();
}

class _HomeScreenState extends State<HomeScreen> {
  VideoPlayerController? _videoController;
  String? _currentVideoUrl;
  bool _isPlaying = false;
  bool _userPaused = false;
  int _videoInitGeneration = 0;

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

  Future<void> _initializeVideo(
    String url, {
    required bool disableAnimations,
  }) async {
    // Dispose any existing controller before switching or skipping non-HTTP URLs,
    // rebuilding immediately so we never render a disposed VideoPlayer.
    final hadActiveVideo = _videoController != null || _isPlaying;
    _disposeVideo();
    if (hadActiveVideo && mounted) {
      setState(() {});
    }

    // Hack: If URL is gs://, we can't play it.
    if (!url.startsWith('http')) {
      _currentVideoUrl = url;
      return;
    }

    final generation = _videoInitGeneration;
    _currentVideoUrl = url;

    final uri = Uri.parse(url);
    final controller =
        widget.videoControllerBuilder?.call(uri) ??
        VideoPlayerController.networkUrl(uri);

    try {
      await controller.initialize();
      if (!mounted || generation != _videoInitGeneration) {
        await controller.dispose();
        return;
      }

      await controller.setVolume(0.0); // Mute to allow auto-play on web
      await controller.setLooping(true);

      if (!disableAnimations && !_userPaused) {
        try {
          await controller.play();
        } catch (e) {
          debugPrint("Video autoplay blocked or failed: $e");
        }
      }

      if (!mounted || generation != _videoInitGeneration) {
        await controller.dispose();
        return;
      }

      controller.addListener(_onVideoControllerUpdate);
      setState(() {
        _videoController = controller;
        _currentVideoUrl = url;
        _isPlaying = controller.value.isPlaying;
      });
    } catch (e) {
      await controller.dispose();
      debugPrint("Video initialization failed: $e");
    }
  }

  void _onVideoControllerUpdate() {
    if (!mounted) return;
    final isPlaying = _videoController?.value.isPlaying ?? false;
    if (isPlaying != _isPlaying) {
      setState(() {
        _isPlaying = isPlaying;
      });
    }
  }

  Future<void> _toggleVideoPlayback() async {
    final controller = _videoController;
    if (controller == null || !controller.value.isInitialized) return;

    if (controller.value.isPlaying) {
      _userPaused = true;
      await controller.pause();
    } else {
      _userPaused = false;
      try {
        await controller.play();
      } catch (e) {
        debugPrint("Video playback failed: $e");
      }
    }

    if (mounted && identical(_videoController, controller)) {
      setState(() {
        _isPlaying = controller.value.isPlaying;
      });
    }
  }

  void _disposeVideo() {
    _videoInitGeneration++;
    _videoController?.removeListener(_onVideoControllerUpdate);
    _videoController?.dispose();
    _videoController = null;
    _currentVideoUrl = null;
    _isPlaying = false;
  }

  @override
  Widget build(BuildContext context) {
    final weatherProvider = Provider.of<WeatherProvider>(context);
    final themeProvider = Provider.of<ThemeProvider>(context);
    final colorScheme = Theme.of(context).colorScheme;

    // Check for video update
    if (weatherProvider.videoUrl == null &&
        (_videoController != null || _currentVideoUrl != null)) {
      _disposeVideo();
    }
    if (weatherProvider.videoUrl != null && weatherProvider.videoUrl != _currentVideoUrl) {
      final videoUrl = weatherProvider.videoUrl!;
      final disableAnimations = MediaQuery.disableAnimationsOf(context);
      _currentVideoUrl = videoUrl;
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (!mounted || _currentVideoUrl != videoUrl) return;
        _initializeVideo(videoUrl, disableAnimations: disableAnimations);
      });
    }

    final isVideoInitialized =
        _videoController != null && _videoController!.value.isInitialized;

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
                // Shared Media Layer (Image, Placeholder, and Video)
                Positioned.fill(
                  child: WeatherMediaView(
                    imageBytes: weatherProvider.imageBytes,
                    imageUrl: weatherProvider.imageUrl,
                    city: weatherProvider.city,
                    altText: weatherProvider.altText,
                    videoController: _videoController,
                    isVideoInitialized: isVideoInitialized,
                  ),
                ),

                // Responsive Bottom Overlay (Status Pill + Action Buttons)
                if (weatherProvider.isLoading ||
                    weatherProvider.statusMessage != null ||
                    weatherProvider.videoUrl != null ||
                    isVideoInitialized ||
                    (!weatherProvider.isLoading &&
                        weatherProvider.city != null &&
                        !weatherProvider.isPresetLoaded))
                  Positioned.fill(
                    child: LayoutBuilder(
                      builder: (context, constraints) {
                        final cardWidth = constraints.maxWidth;
                        final cardHeight = constraints.maxHeight;
                        final showStatusPill = weatherProvider.isLoading ||
                            weatherProvider.statusMessage != null;

                        final Widget? downloadButton =
                            weatherProvider.videoUrl != null
                                ? MediaOverlayActionButton(
                                    key: const Key('btn_download'),
                                    icon: Icons.download,
                                    tooltip: 'Download weather video',
                                    onPressed: () => _handleDownloadVideo(
                                      context,
                                      weatherProvider,
                                      colorScheme,
                                    ),
                                  )
                                : null;

                        final Widget? playPauseButton = isVideoInitialized
                            ? MediaOverlayActionButton(
                                key: const Key('btn_play_pause'),
                                icon: _isPlaying
                                    ? Icons.pause
                                    : Icons.play_arrow,
                                tooltip: _isPlaying
                                    ? 'Pause background video'
                                    : 'Play background video',
                                onPressed: _toggleVideoPlayback,
                              )
                            : null;

                        final Widget? regenerateButton =
                            (!weatherProvider.isLoading &&
                                    weatherProvider.city != null &&
                                    !weatherProvider.isPresetLoaded)
                                ? MediaOverlayActionButton(
                                    key: const Key('btn_regenerate'),
                                    icon: Icons.refresh,
                                    tooltip: 'Regenerate weather art',
                                    onPressed: () {
                                      weatherProvider.fetchWeather(
                                        city: weatherProvider.city!,
                                      );
                                    },
                                  )
                                : null;

                        final visibleButtons = <Widget>[
                          ?downloadButton,
                          ?playPauseButton,
                          ?regenerateButton,
                        ];

                        final bottomPadding = cardWidth >= 184 ? 30.0 : 16.0;
                        final pillButtonGap = cardWidth >= 184 ? 12.0 : 8.0;

                        return Align(
                          alignment: Alignment.bottomCenter,
                          child: Padding(
                            padding: EdgeInsets.only(bottom: bottomPadding),
                            child: Column(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                if (showStatusPill)
                                  _StatusPill(
                                    statusMessage:
                                        weatherProvider.statusMessage,
                                    maxHeight: cardHeight * 0.45,
                                  ),
                                if (showStatusPill && visibleButtons.isNotEmpty)
                                  SizedBox(height: pillButtonGap),
                                if (visibleButtons.isNotEmpty)
                                  _buildOverlayActionBar(
                                    cardWidth: cardWidth,
                                    downloadButton: downloadButton,
                                    playPauseButton: playPauseButton,
                                    regenerateButton: regenerateButton,
                                    visibleButtons: visibleButtons,
                                  ),
                              ],
                            ),
                          ),
                        );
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

  Widget _buildOverlayActionBar({
    required double cardWidth,
    required Widget? downloadButton,
    required Widget? playPauseButton,
    required Widget? regenerateButton,
    required List<Widget> visibleButtons,
  }) {
    if (cardWidth >= 184) {
      return Padding(
        padding: const EdgeInsets.symmetric(horizontal: 20),
        child: Row(
          children: [
            Expanded(
              child: Align(
                alignment: Alignment.centerLeft,
                child: downloadButton ?? const SizedBox.shrink(),
              ),
            ),
            playPauseButton ?? const SizedBox.shrink(),
            Expanded(
              child: Align(
                alignment: Alignment.centerRight,
                child: regenerateButton ?? const SizedBox.shrink(),
              ),
            ),
          ],
        ),
      );
    }

    if (cardWidth >= 160) {
      return Padding(
        padding: const EdgeInsets.symmetric(horizontal: 8),
        child: Row(
          mainAxisAlignment: MainAxisAlignment.spaceEvenly,
          children: visibleButtons,
        ),
      );
    }

    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 8),
      child: Wrap(
        alignment: WrapAlignment.center,
        spacing: 8,
        runSpacing: 8,
        children: visibleButtons,
      ),
    );
  }

  Future<void> _handleDownloadVideo(
    BuildContext context,
    WeatherProvider weatherProvider,
    ColorScheme colorScheme,
  ) async {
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
  }
}

class _StatusPill extends StatefulWidget {
  final String? statusMessage;
  final double? maxHeight;

  const _StatusPill({
    required this.statusMessage,
    this.maxHeight,
  });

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
  int _phraseIndex = 0;
  bool? _userPaused;

  String get _currentPhrase => _loadingPhrases[_phraseIndex];

  bool get _isAnimating =>
      widget.statusMessage != null &&
      widget.statusMessage!.contains("Animating");

  bool _isPaused(BuildContext context) =>
      _userPaused ?? MediaQuery.disableAnimationsOf(context);

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _syncCycling(isPaused: _isPaused(context));
  }

  @override
  void didUpdateWidget(covariant _StatusPill oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (_isAnimating) {
      _syncCycling(isPaused: _isPaused(context));
    } else {
      _stopCycling();
    }
  }

  void _syncCycling({required bool isPaused}) {
    if (_isAnimating && !isPaused) {
      _startCycling();
    } else {
      _pauseCycling();
    }
  }

  void _startCycling() {
    if (_statusTimer != null && _statusTimer!.isActive) return;
    _statusTimer = Timer.periodic(const Duration(seconds: 4), (_) {
      if (mounted) {
        setState(() {
          _phraseIndex = (_phraseIndex + 1) % _loadingPhrases.length;
        });
      }
    });
  }

  void _pauseCycling() {
    _statusTimer?.cancel();
    _statusTimer = null;
  }

  void _stopCycling() {
    _pauseCycling();
    _phraseIndex = 0;
  }

  void _togglePaused(bool currentlyPaused) {
    final nextPaused = !currentlyPaused;
    setState(() {
      _userPaused = nextPaused;
      _syncCycling(isPaused: nextPaused);
    });
  }

  @override
  void dispose() {
    _pauseCycling();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final isPaused = _isPaused(context);

    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 12),
      child: Center(
        child: Container(
          constraints: widget.maxHeight != null
              ? BoxConstraints(maxHeight: widget.maxHeight!)
              : null,
          padding: const EdgeInsets.fromLTRB(16, 0, 4, 0),
          decoration: BoxDecoration(
            color: Colors.black.withValues(alpha: 0.6),
            borderRadius: BorderRadius.circular(24),
            border: Border.all(color: Colors.white10),
          ),
          child: SingleChildScrollView(
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                SizedBox(
                  width: 16,
                  height: 16,
                  child: isPaused
                      ? const Icon(
                          Icons.pending_outlined,
                          size: 16,
                          color: Colors.yellowAccent,
                        )
                      : const CircularProgressIndicator(
                          color: Colors.yellowAccent,
                          strokeWidth: 2,
                        ),
                ),
                const SizedBox(width: 10),
                Flexible(
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: 8),
                    child: Text(
                      _isAnimating
                          ? "Animating (Veo 3.1)... $_currentPhrase"
                          : (widget.statusMessage ?? "Loading..."),
                      softWrap: true,
                      style: GoogleFonts.lato(
                        color: Colors.white,
                        fontSize: 12,
                        fontWeight: FontWeight.w500,
                      ),
                    ),
                  ),
                ),
                const SizedBox(width: 4),
                AccessibleIconButton(
                  key: const Key('btn_status_pill_pause_resume'),
                  label: isPaused
                      ? 'Resume status updates'
                      : 'Pause status updates',
                  icon: Icon(
                    isPaused ? Icons.play_arrow : Icons.pause,
                    color: Colors.white,
                    size: 18,
                  ),
                  onPressed: () => _togglePaused(isPaused),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
