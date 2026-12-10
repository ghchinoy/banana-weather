import 'package:material_ui/material_ui.dart';

/// A small translucent overlay [FloatingActionButton] wrapper that requires a
/// non-empty accessible [label].
///
/// The [label] is passed to Material's [FloatingActionButton.tooltip], which
/// exposes the accessible name natively to assistive technologies on Flutter
/// Web without duplicating announcements via `Icon.semanticLabel` or nested
/// `Semantics`.
class AccessibleOverlayActionButton extends StatelessWidget {
  final IconData icon;
  final String label;
  final VoidCallback? onPressed;
  final Object? heroTag;

  AccessibleOverlayActionButton({
    super.key,
    required this.icon,
    required this.label,
    required this.onPressed,
    this.heroTag,
  }) : assert(
          label.trim().isNotEmpty,
          'AccessibleOverlayActionButton requires a non-empty label.',
        );

  @override
  Widget build(BuildContext context) {
    return FloatingActionButton.small(
      heroTag: heroTag,
      tooltip: label,
      onPressed: onPressed,
      backgroundColor: Colors.white.withValues(alpha: 0.2),
      foregroundColor: Colors.white,
      elevation: 0,
      child: Icon(icon),
    );
  }
}
