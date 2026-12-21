module dashbord

go 1.26.0

require (
	github.com/go-chi/chi/v5 v5.2.1
	github.com/google/uuid v1.6.0
	github.com/gorilla/websocket v1.5.3
	github.com/tp-life/dashbord/modules/assets v0.0.0
	github.com/tp-life/dashbord/modules/books v0.0.0
	github.com/tp-life/dashbord/modules/codelab v0.0.0
	github.com/tp-life/dashbord/modules/collect v0.0.0
	github.com/tp-life/dashbord/modules/devtools v0.0.0
	github.com/tp-life/dashbord/modules/github v0.0.0
	github.com/tp-life/dashbord/modules/hot v0.0.0
	github.com/tp-life/dashbord/modules/market v0.0.0
	github.com/tp-life/dashbord/modules/notes v0.0.0
	github.com/tp-life/dashbord/modules/practice v0.0.0
	github.com/tp-life/dashbord/modules/projects v0.0.0
	github.com/tp-life/dashbord/modules/push v0.0.0
	github.com/tp-life/dashbord/modules/rss v0.0.0
	github.com/tp-life/dashbord/modules/schedule v0.0.0
	github.com/tp-life/dashbord/modules/warnings v0.0.0
	github.com/tp-life/dashbord/pkg/workbench v0.0.0
	go.yaml.in/yaml/v3 v3.0.5
	golang.org/x/crypto v0.55.0
	golang.org/x/net v0.58.0
	modernc.org/sqlite v1.37.0
)

require (
	github.com/BurntSushi/toml v1.6.0 // indirect
	github.com/alecthomas/chroma/v2 v2.27.0 // indirect
	github.com/go-shiori/go-readability v0.0.0-20251205110129-5db1dc9836f0 // indirect
	github.com/microcosm-cc/bluemonday v1.0.27 // indirect
	github.com/mmcdole/gofeed v1.5.0 // indirect
	github.com/pkg/sftp v1.13.9 // indirect
	github.com/shirou/gopsutil/v4 v4.25.6 // indirect
	github.com/yuin/goldmark v1.8.7 // indirect
	github.com/yuin/goldmark-highlighting/v2 v2.0.0-20230729083705-37449abec8cc // indirect
	golang.org/x/image v0.49.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)

require (
	github.com/JohannesKaufmann/dom v0.3.1 // indirect
	github.com/JohannesKaufmann/html-to-markdown/v2 v2.5.2 // indirect
	github.com/andybalholm/cascadia v1.3.4 // indirect
	github.com/anthropics/anthropic-sdk-go/v2 v2.15.0
	github.com/araddon/dateparse v0.0.0-20210429162001-6b43995a97de // indirect
	github.com/aymerick/douceur v0.2.0 // indirect
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/dlclark/regexp2/v2 v2.2.1 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/ebitengine/purego v0.8.4 // indirect
	github.com/go-logr/logr v1.4.2 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-ole/go-ole v1.2.6 // indirect
	github.com/go-shiori/dom v0.0.0-20230515143342-73569d674e1c // indirect
	github.com/gogs/chardet v0.0.0-20211120154057-b7413eaefb8f // indirect
	github.com/gorilla/css v1.0.1 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/kr/fs v0.1.0 // indirect
	github.com/lufia/plan9stats v0.0.0-20211012122336-39d0f177ccd0 // indirect
	github.com/mattn/go-isatty v0.0.22 // indirect
	github.com/mmcdole/goxpp/v2 v2.0.0 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	github.com/power-devops/perfstat v0.0.0-20260916203055-22a1a467d9f0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/standard-webhooks/standard-webhooks/libraries v0.0.1 // indirect
	github.com/tidwall/gjson v1.18.0 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	github.com/tklauser/go-sysconf v0.4.0 // indirect
	github.com/tklauser/numcpus v0.12.0 // indirect
	github.com/tp-life/dashbord/modules/deploy v0.0.0
	github.com/tp-life/dashbord/modules/frp v0.0.0
	github.com/tp-life/dashbord/modules/hostkit v0.0.0
	github.com/tp-life/dashbord/modules/localsvc v0.0.0
	github.com/yusufpapurcu/wmi v1.2.4 // indirect
	go.opentelemetry.io/auto/sdk v1.1.0 // indirect
	go.opentelemetry.io/otel v1.33.0 // indirect
	go.opentelemetry.io/otel/metric v1.33.0 // indirect
	go.opentelemetry.io/otel/trace v1.33.0 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
	golang.org/x/exp v0.0.0-20250305212735-054e65f0b394 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	modernc.org/libc v1.62.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.9.1 // indirect
)

replace (
	github.com/tp-life/dashbord/modules/assets => ./modules/assets
	github.com/tp-life/dashbord/modules/books => ./modules/books
	github.com/tp-life/dashbord/modules/codelab => ./modules/codelab
	github.com/tp-life/dashbord/modules/collect => ./modules/collect
	github.com/tp-life/dashbord/modules/devtools => ./modules/devtools
	github.com/tp-life/dashbord/modules/github => ./modules/github
	github.com/tp-life/dashbord/modules/hot => ./modules/hot
	github.com/tp-life/dashbord/modules/market => ./modules/market
	github.com/tp-life/dashbord/modules/notes => ./modules/notes
	github.com/tp-life/dashbord/modules/practice => ./modules/practice
	github.com/tp-life/dashbord/modules/projects => ./modules/projects
	github.com/tp-life/dashbord/modules/push => ./modules/push
	github.com/tp-life/dashbord/modules/rss => ./modules/rss
	github.com/tp-life/dashbord/modules/schedule => ./modules/schedule
	github.com/tp-life/dashbord/modules/warnings => ./modules/warnings
	github.com/tp-life/dashbord/pkg/workbench => ./pkg/workbench
)

replace github.com/tp-life/dashbord/modules/hostkit => ./modules/hostkit

replace github.com/tp-life/dashbord/modules/localsvc => ./modules/localsvc

replace github.com/tp-life/dashbord/modules/frp => ./modules/frp

replace github.com/tp-life/dashbord/modules/deploy => ./modules/deploy
