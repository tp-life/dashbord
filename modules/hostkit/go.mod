module github.com/tp-life/dashbord/modules/hostkit

go 1.26.0

require (
	github.com/gorilla/websocket v1.5.3
	github.com/tp-life/dashbord/pkg/workbench v0.0.0
)

replace github.com/tp-life/dashbord/pkg/workbench => ../../pkg/workbench
