import 'dart:math' as math;
import 'package:material_ui/material_ui.dart';

/// Composites [foreground] over an opaque [background] using standard
/// alpha-over blending (SrcOver).
Color compositeOver(Color foreground, Color background) {
  final double alpha = foreground.a;
  final double invAlpha = 1.0 - alpha;
  final double r = foreground.r * alpha + background.r * invAlpha;
  final double g = foreground.g * alpha + background.g * invAlpha;
  final double b = foreground.b * alpha + background.b * invAlpha;
  return Color.from(alpha: 1.0, red: r, green: g, blue: b);
}

double _linearizeChannel(double c) {
  return c <= 0.04045 ? c / 12.92 : math.pow((c + 0.055) / 1.055, 2.4).toDouble();
}

/// Computes WCAG 2.2 relative luminance of an opaque color.
double relativeLuminance(Color color) {
  final double r = _linearizeChannel(color.r);
  final double g = _linearizeChannel(color.g);
  final double b = _linearizeChannel(color.b);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/// Computes the WCAG 2.2 contrast ratio between two opaque colors.
double contrastRatio(Color a, Color b) {
  final double l1 = relativeLuminance(a);
  final double l2 = relativeLuminance(b);
  final double lighter = math.max(l1, l2);
  final double darker = math.min(l1, l2);
  return (lighter + 0.05) / (darker + 0.05);
}
