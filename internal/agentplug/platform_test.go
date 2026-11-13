package agentplug

import (
	"runtime"
	"testing"
)

func TestPlatformChoosesAgentAndLibraryPaths(t *testing.T) {
	agent, err := compileSrc(t, `
const root = "~/" + magpie.platform;
if (typeof process !== "undefined" || typeof require !== "undefined" || typeof fetch !== "undefined")
  throw new Error("the platform must not add host APIs");
export const agent = {
  id: "platform-probe", config: root + "/config.json", model: "model",
  dir: root, library: { skills: root + "/skills", mcp: root + "/mcp.json", mcpFormat: "opencode" }
};
`)
	if err != nil {
		t.Fatal(err)
	}
	root := "~/" + runtime.GOOS
	if agent.Desc.Config != root+"/config.json" || agent.Desc.Dir != root ||
		agent.Desc.Library.Skills != root+"/skills" || agent.Desc.Library.MCP != root+"/mcp.json" {
		t.Fatalf("platform paths: %+v", agent.Desc)
	}
}
