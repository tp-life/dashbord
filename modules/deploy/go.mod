module github.com/tp-life/dashbord/modules/deploy

go 1.26.0

require (
	github.com/google/uuid v1.6.0
	github.com/tp-life/dashbord/modules/hostkit v0.0.0
	github.com/tp-life/dashbord/modules/projects v0.0.0
	github.com/tp-life/dashbord/pkg/workbench v0.0.0
	golang.org/x/crypto v0.55.0
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/go-chi/chi/v5 v5.2.1 // indirect
	github.com/mattn/go-isatty v0.0.22 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/exp v0.0.0-20250305212735-054e65f0b394 // indirect
	golang.org/x/sys v0.51.0 // indirect
	modernc.org/libc v1.62.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.9.1 // indirect
	modernc.org/sqlite v1.37.0 // indirect
)

replace (
	github.com/tp-life/dashbord/modules/hostkit => ../hostkit
	github.com/tp-life/dashbord/modules/projects => ../projects
	github.com/tp-life/dashbord/pkg/workbench => ../../pkg/workbench
)
