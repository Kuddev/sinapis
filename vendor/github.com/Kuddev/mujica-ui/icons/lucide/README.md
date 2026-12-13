# Lucide desktop subset

75 distinct SVG icons with four compatibility names from [Lucide](https://github.com/lucide-icons/lucide/tree/8e3f283942b76e31d97515695d2cc250db1f2fa4),
revision `8e3f283942b76e31d97515695d2cc250db1f2fa4`. Geometry is preserved; stroke width is 1.5 logical pixels.
Draw at 16, 20 or 24 logical pixels. Icons use the supplied text color and carry no runtime parser.

`LICENSE` is the complete upstream license, including the MIT notice for Feather-derived icons.

Regenerate from the committed SVG files:

```sh
go generate ./icons/lucide
```


The compiler's `-static` mode emits literal `gfx.PathCommand` values. An unused
import links no glyph symbols or package initializer; a linkage test checks this.
On Linux arm64 with Go 1.27.3, the stripped blank-import program decreased from
1,433,272 to 1,340,760 bytes when constructor calls were replaced with literals.
