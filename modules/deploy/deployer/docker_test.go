package deployer_test

import (
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/deploy/deployer"
)

func TestBuildDockerRunCmd(t *testing.T) {
	dep := &model.Deployment{
		ProjectSlug:  "api",
		InstanceName: "node-2",
		RemoteDir:    "/opt/dashbord/apps/api-node-2",
		ServiceName:  "dashbord-api-node-2",
		ProcessMode:  "docker",
		DockerConfig: model.DockerConfig{
			DeployMode:    "dockerfile",
			Ports:         []string{"127.0.0.1:8081:8080"},
			Volumes:       []string{"./data:/app/data", "/var/log/api:/logs"},
			Network:       "app-net",
			RestartPolicy: "always",
			ExtraArgs:     "--memory 512m",
			Command:       "./server --prod",
		},
	}

	cmd := deployer.BuildDockerRunCmd(dep, "dashbord-api-node-2:20261128")
	for _, want := range []string{
		"docker run -d",
		"--name 'dashbord-api-node-2'",
		"--restart 'always'",
		"--env-file '/opt/dashbord/apps/api-node-2/shared/.env'",
		"--network 'app-net'",
		"-p '127.0.0.1:8081:8080'",
		"-v '/opt/dashbord/apps/api-node-2/shared/data:/app/data'",
		"-v '/var/log/api:/logs'",
		"--memory 512m",
		"'dashbord-api-node-2:20261128'",
		"./server --prod",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("expected docker cmd to contain %q, got:\n%s", want, cmd)
		}
	}
}
