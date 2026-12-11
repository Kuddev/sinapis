package design

import "github.com/Kuddev/mujica-ui/gfx"

// Custom 24x24 vector icons supplementing the bundled Lucide subset.
var (
	MinusIcon = gfx.Icon{
		ViewBox: 24.0,
		Stroke:  2.0,
		Cap:     gfx.CapRound,
		Join:    gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(5.0, 12.0),
			gfx.LineTo(19.0, 12.0),
		},
	}

	VolumeUpIcon = gfx.Icon{
		ViewBox: 24.0,
		Stroke:  2.0,
		Cap:     gfx.CapRound,
		Join:    gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(11.0, 5.0),
			gfx.LineTo(6.0, 9.0),
			gfx.LineTo(2.0, 9.0),
			gfx.LineTo(2.0, 15.0),
			gfx.LineTo(6.0, 15.0),
			gfx.LineTo(11.0, 19.0),
			gfx.ClosePath(),
			gfx.MoveTo(15.5, 8.5),
			gfx.CubicTo(17.5, 10.5, 17.5, 13.5, 15.5, 15.5),
			gfx.MoveTo(19.0, 5.0),
			gfx.CubicTo(22.5, 8.5, 22.5, 15.5, 19.0, 19.0),
		},
	}

	VolumeDownIcon = gfx.Icon{
		ViewBox: 24.0,
		Stroke:  2.0,
		Cap:     gfx.CapRound,
		Join:    gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(11.0, 5.0),
			gfx.LineTo(6.0, 9.0),
			gfx.LineTo(2.0, 9.0),
			gfx.LineTo(2.0, 15.0),
			gfx.LineTo(6.0, 15.0),
			gfx.LineTo(11.0, 19.0),
			gfx.ClosePath(),
			gfx.MoveTo(15.5, 9.0),
			gfx.CubicTo(17.2, 10.7, 17.2, 13.3, 15.5, 15.0),
		},
	}

	CameraIcon = gfx.Icon{
		ViewBox: 24.0,
		Stroke:  2.0,
		Cap:     gfx.CapRound,
		Join:    gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(4.0, 7.0),
			gfx.LineTo(7.5, 7.0),
			gfx.LineTo(9.2, 4.5),
			gfx.LineTo(14.8, 4.5),
			gfx.LineTo(16.5, 7.0),
			gfx.LineTo(20.0, 7.0),
			gfx.LineTo(21.0, 8.0),
			gfx.LineTo(21.0, 18.0),
			gfx.LineTo(20.0, 19.0),
			gfx.LineTo(4.0, 19.0),
			gfx.LineTo(3.0, 18.0),
			gfx.LineTo(3.0, 8.0),
			gfx.ClosePath(),
			gfx.MoveTo(12.0, 9.5),
			gfx.CubicTo(13.9, 9.5, 15.5, 11.1, 15.5, 13.0),
			gfx.CubicTo(15.5, 14.9, 13.9, 16.5, 12.0, 16.5),
			gfx.CubicTo(10.1, 16.5, 8.5, 14.9, 8.5, 13.0),
			gfx.CubicTo(8.5, 11.1, 10.1, 9.5, 12.0, 9.5),
			gfx.ClosePath(),
		},
	}

	MultitaskIcon = gfx.Icon{
		ViewBox: 24.0,
		Stroke:  2.0,
		Cap:     gfx.CapRound,
		Join:    gfx.JoinRound,
		Commands: []gfx.PathCommand{
			gfx.MoveTo(8.0, 5.0),
			gfx.LineTo(19.0, 5.0),
			gfx.LineTo(19.0, 16.0),
			gfx.LineTo(8.0, 16.0),
			gfx.ClosePath(),
			gfx.MoveTo(5.0, 9.0),
			gfx.LineTo(5.0, 19.0),
			gfx.LineTo(15.0, 19.0),
		},
	}
)
