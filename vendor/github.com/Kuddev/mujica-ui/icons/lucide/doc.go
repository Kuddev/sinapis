// Package lucide provides a compiled desktop subset of Lucide outline icons.
// Draw the immutable icons at 16, 20 or 24 logical pixels with a semantic text color.
//
//go:generate go run ../../cmd/mujica icons -static -theme-stroke -o icons.go -pkg lucide -license LICENSE sources
package lucide
