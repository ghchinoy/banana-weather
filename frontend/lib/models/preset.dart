class Preset {
  final String id;
  final String name;
  final String? category;
  final String imageUrl;
  final String videoUrl;
  final String? altText;
  final DateTime? lastUpdated;

  Preset({
    required this.id,
    required this.name,
    this.category,
    required this.imageUrl,
    required this.videoUrl,
    this.altText,
    this.lastUpdated,
  });

  factory Preset.fromJson(Map<String, dynamic> json) {
    final rawAltText = json['alt_text'] as String?;
    final trimmedAltText = rawAltText?.trim();
    return Preset(
      id: json['id'],
      name: json['name'],
      category: json['category'],
      imageUrl: json['image_url'],
      videoUrl: json['video_url'],
      altText: (trimmedAltText != null && trimmedAltText.isNotEmpty)
          ? trimmedAltText
          : null,
      lastUpdated: json['last_updated'] != null 
          ? DateTime.parse(json['last_updated']) 
          : null,
    );
  }
}
