//go:build !race

package fitness

// raceSlowdown 一般模式不縮減亂數組句次數.
const raceSlowdown = 1
