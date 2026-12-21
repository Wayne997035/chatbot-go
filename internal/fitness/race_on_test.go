//go:build race

package fitness

// raceSlowdown 競態偵測模式下程式慢數十倍（gate 與 CI 都開 -race -cover），亂數組句的次數依此縮減，固定句照跑.
const raceSlowdown = 10
