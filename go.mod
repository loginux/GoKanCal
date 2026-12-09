module gokancal

go 1.26.0

// 唯一依赖：pure-Go 的 SQLite 驱动（不依赖 CGO，交叉编译不受影响）。
// 版本已由 go mod tidy 锁定，go.sum 随仓库提供，直接 go build 即可。
// 注意：该驱动要求 Go 1.26，本机版本低时 go 会自动下载对应 toolchain。

require modernc.org/sqlite v1.64.0

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)
