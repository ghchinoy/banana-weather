import 'package:material_ui/material_ui.dart';

/// An [IconButton] wrapper that requires a non-empty accessible [label].
///
/// The [label] is passed to Material's [IconButton.tooltip], which exposes the
/// accessible name natively to assistive technologies on Flutter Web without
/// duplicating announcements via `Icon.semanticLabel` or nested `Semantics`.
class AccessibleIconButton extends StatelessWidget {
  final Widget icon;
  final String label;
  final VoidCallback? onPressed;
  final EdgeInsetsGeometry? padding;
  final BoxConstraints? constraints;
  final Color? color;
  final double? iconSize;
  final VisualDensity? visualDensity;

  AccessibleIconButton({
    super.key,
    required this.icon,
    required this.label,
    required this.onPressed,
    this.padding,
    this.constraints,
    this.color,
    this.iconSize,
    this.visualDensity,
  }) : assert(
          label.trim().isNotEmpty,
          'AccessibleIconButton requires a non-empty label.',
        );

  @override
  Widget build(BuildContext context) {
    return IconButton(
      icon: icon,
      tooltip: label,
      onPressed: onPressed,
      padding: padding,
      constraints: constraints ??
          const BoxConstraints(minWidth: 48.0, minHeight: 48.0),
      color: color,
      iconSize: iconSize,
      visualDensity: visualDensity,
    );
  }
}
