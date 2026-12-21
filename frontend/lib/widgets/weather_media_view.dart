import 'dart:typed_data';
import 'package:material_ui/material_ui.dart';
import 'package:video_player/video_player.dart';

/// Shared media view for HomeScreen weather art and looping video.
///
/// - Decorative placeholder art is excluded from semantics (WCAG H67).
/// - Forecast imagery and looping video are merged into a single semantic image
///   node with a descriptive text alternative (WCAG G94, ARIA6, G100).
class WeatherMediaView extends StatelessWidget {
  static const String placeholderAssetPath =
      'assets/images/placeholder_vertical.webp';

  const WeatherMediaView({
    super.key,
    required this.imageBytes,
    required this.imageUrl,
    required this.city,
    required this.altText,
    required this.videoController,
    required this.isVideoInitialized,
  });

  final Uint8List? imageBytes;
  final String? imageUrl;
  final String? city;
  final String? altText;
  final VideoPlayerController? videoController;
  final bool isVideoInitialized;

  static String buildSemanticLabel({
    String? altText,
    String? city,
    required bool isVideoInitialized,
  }) {
    final trimmedAlt = altText?.trim();
    final cleanAlt =
        (trimmedAlt != null && trimmedAlt.isNotEmpty) ? trimmedAlt : null;
    final trimmedCity = city?.trim();
    final cleanCity =
        (trimmedCity != null && trimmedCity.isNotEmpty) ? trimmedCity : null;

    if (isVideoInitialized) {
      if (cleanAlt != null) {
        return 'Animated weather scene: $cleanAlt';
      }
      if (cleanCity != null) {
        return 'Animated weather forecast scene for $cleanCity';
      }
      return 'Animated weather forecast scene';
    }

    if (cleanAlt != null) {
      return cleanAlt;
    }
    if (cleanCity != null) {
      return 'Weather forecast art for $cleanCity';
    }
    return 'Weather forecast art';
  }

  @override
  Widget build(BuildContext context) {
    final hasImageUrl = imageUrl != null && imageUrl!.isNotEmpty;
    final hasVideo = isVideoInitialized && videoController != null;
    final hasForecastMedia = imageBytes != null || hasImageUrl || hasVideo;

    final Widget imageWidget;
    if (imageBytes != null) {
      imageWidget = Image.memory(
        imageBytes!,
        fit: BoxFit.cover,
        excludeFromSemantics: true,
      );
    } else if (hasImageUrl) {
      imageWidget = Image.network(
        imageUrl!,
        fit: BoxFit.cover,
        excludeFromSemantics: true,
      );
    } else {
      imageWidget = Image.asset(
        placeholderAssetPath,
        fit: BoxFit.cover,
        excludeFromSemantics: true,
      );
    }

    if (!hasForecastMedia) {
      return imageWidget;
    }

    final label = buildSemanticLabel(
      altText: altText,
      city: city,
      isVideoInitialized: hasVideo,
    );

    return Semantics(
      container: true,
      image: true,
      excludeSemantics: true,
      label: label,
      child: Stack(
        fit: StackFit.expand,
        children: [
          imageWidget,
          if (hasVideo)
            FittedBox(
              fit: BoxFit.cover,
              child: SizedBox(
                width: videoController!.value.size.width,
                height: videoController!.value.size.height,
                child: VideoPlayer(videoController!),
              ),
            ),
        ],
      ),
    );
  }
}
