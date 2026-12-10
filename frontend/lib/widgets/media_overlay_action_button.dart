import 'package:material_ui/material_ui.dart';

/// A high-contrast scrim overlay action button designed to sit over dynamic
/// weather artwork and video frames while meeting WCAG 2.2 AA non-text
/// contrast, focus visibility, and 48x48 interactive target requirements
/// (SC 1.4.11, SC 2.5.8, G207, and G195).
class MediaOverlayActionButton extends StatefulWidget {
  MediaOverlayActionButton({
    super.key,
    required this.icon,
    required this.tooltip,
    required this.onPressed,
    this.focusNode,
  }) : assert(
          tooltip.trim().isNotEmpty,
          'MediaOverlayActionButton requires a non-empty tooltip.',
        );

  /// High-opacity dark charcoal scrim (#1C1C22 at ~90% opacity, >= 85%).
  static const Color scrimColor = Color(0xE61C1C22);

  /// Crisp light 1px border to separate the button from dark artwork.
  static const Color borderColor = Color(0xCCFFFFFF);

  /// Bright pure white icon for > 12:1 contrast against the dark scrim.
  static const Color iconColor = Colors.white;

  /// High-contrast yellow inner focus ring paired with a dark outer halo so
  /// keyboard focus achieves >= 3:1 contrast over both black and white scenes.
  static const Color focusRingColor = Color(0xFFFFEA00);
  static const Color focusOuterRingColor = Color(0xFF121216);

  static const double visualSize = 44.0;
  static const double minTapTargetSize = 48.0;
  static const double borderRadius = 12.0;

  final IconData icon;
  final String tooltip;
  final VoidCallback? onPressed;
  final FocusNode? focusNode;

  @override
  State<MediaOverlayActionButton> createState() =>
      _MediaOverlayActionButtonState();
}

class _MediaOverlayActionButtonState extends State<MediaOverlayActionButton> {
  bool _isFocused = false;

  @override
  Widget build(BuildContext context) {
    final radius = BorderRadius.circular(MediaOverlayActionButton.borderRadius);

    return Semantics(
      button: true,
      enabled: widget.onPressed != null,
      child: Tooltip(
        message: widget.tooltip,
        child: Material(
          type: MaterialType.transparency,
          borderRadius: radius,
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            focusNode: widget.focusNode,
            onTap: widget.onPressed,
            onFocusChange: (focused) {
              if (_isFocused != focused) {
                setState(() {
                  _isFocused = focused;
                });
              }
            },
            borderRadius: radius,
            hoverColor: Colors.white.withValues(alpha: 0.12),
            splashColor: Colors.white.withValues(alpha: 0.24),
            focusColor: Colors.transparent,
            child: ConstrainedBox(
              constraints: const BoxConstraints(
                minWidth: MediaOverlayActionButton.minTapTargetSize,
                minHeight: MediaOverlayActionButton.minTapTargetSize,
              ),
              child: Center(
                widthFactor: 1.0,
                heightFactor: 1.0,
                child: AnimatedContainer(
                  duration: const Duration(milliseconds: 120),
                  width: MediaOverlayActionButton.visualSize,
                  height: MediaOverlayActionButton.visualSize,
                  decoration: BoxDecoration(
                    color: MediaOverlayActionButton.scrimColor,
                    borderRadius: radius,
                    border: Border.all(
                      color: _isFocused
                          ? MediaOverlayActionButton.focusRingColor
                          : MediaOverlayActionButton.borderColor,
                      width: _isFocused ? 2.5 : 1.0,
                    ),
                    boxShadow: _isFocused
                        ? const [
                            BoxShadow(
                              color:
                                  MediaOverlayActionButton.focusOuterRingColor,
                              spreadRadius: 2.0,
                              blurRadius: 0.0,
                            ),
                          ]
                        : const [
                            BoxShadow(
                              color: Color(0x40000000),
                              blurRadius: 6.0,
                              offset: Offset(0, 2),
                            ),
                          ],
                  ),
                  child: Center(
                    child: Icon(
                      widget.icon,
                      color: MediaOverlayActionButton.iconColor,
                      size: 22,
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
