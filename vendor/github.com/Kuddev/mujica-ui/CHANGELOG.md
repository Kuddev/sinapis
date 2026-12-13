# Changelog

## Unreleased — Sinapis UI v4

- Fixed pixel widths/heights no longer shrink implicitly on the main axis. Set
  `Shrink(1)` where intentional compression is required. `Grow` still overrides
  a fixed main-axis dimension; debug diagnostics identify that conflict.
- Added HoverWithin, FocusWithin and Reveal, stable overlay anchors, PaintInset,
  EdgeFade, Reserve/Skeleton, selected buttons, inline links, outlined Select,
  independent Drawer panel/scrim insets, and opt-in layout/text inspection.
- IconOnly composes with size modifiers in either order. Backgrounds on themed
  buttons, selects and choices inherit their control radius unless explicitly set.
- Desktop themes use size-specific icon strokes, coordinated Windows CJK weights,
  independent off-switch colors and an animated Choice selection. Classic/Vega
  retain their existing zero-token recipes and source-scaled icon strokes.
- See [the implementation and validation record](docs/ui-v4.md) for M1–M20,
  migration examples, native render evidence, benchmarks and the existing gallery
  test failure reproduced on the original baseline.
