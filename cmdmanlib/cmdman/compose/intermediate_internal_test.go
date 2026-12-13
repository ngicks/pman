package compose

import (
	"testing"

	"gotest.tools/v3/assert"

	"github.com/ngicks/cmdman/cmdmanlib/cmdman/lifecycle"
	"github.com/ngicks/cmdman/common/model"
)

// replicaLabels are the labels by which compose verbs select and read the
// commands of a project. No intermediate may carry any of them.
var replicaLabels = []string{
	LabelProject, LabelWorkdir, LabelCommand, LabelScaleIndex, LabelScale, LabelFile,
	LabelConfigHash,
}

func TestLifecycleContext(t *testing.T) {
	ctx := lifecycleContext("proj", "/wd", "web", 2)

	assert.DeepEqual(t, ctx.Labels, map[string]string{
		LabelHooksProject:       "proj",
		LabelHooksWorkdir:       "/wd",
		LabelResourceCommand:    "web",
		LabelResourceScaleIndex: "2",
	})
	for _, k := range replicaLabels {
		_, ok := ctx.Labels[k]
		assert.Assert(t, !ok, "intermediate labels carry %s", k)
	}
	assert.DeepEqual(t, ctx.EnvAliases, map[string]string{
		lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_NAME:  ENV_CMDMAN_COMPOSE_HOOK_NAME,
		lifecycle.ENV_CMDMAN_LIFECYCLE_HOOK_EVENT: ENV_CMDMAN_COMPOSE_HOOK_EVENT,
		lifecycle.ENV_CMDMAN_RESOURCE_KEY:         ENV_CMDMAN_COMPOSE_RESOURCE_KEY,
		lifecycle.ENV_CMDMAN_RESOURCE_VALUE:       ENV_CMDMAN_COMPOSE_RESOURCE_VALUE,
	})
}

func TestHolderRefAndDisplay(t *testing.T) {
	f := newFakeCmdman()
	r := testHookReplica()
	r.ScaleIndex = 2
	r.Name = r.resourceRef("").replicaName()
	h := testHolder(r, "net", "net-123", &lifecycle.Release{
		Event: model.LifecycleStopPost, Args: []string{"podman", "network", "rm"},
		OnError: model.OnErrorIgnore,
	})
	h.Env = append(h.Env, ENV_CMDMAN_COMPOSE_SCALE+"=3")
	f.putHolder(h)

	stored, ok := f.get(lifecycle.HolderName(r.Name, "net"))
	assert.Assert(t, ok)
	for _, k := range replicaLabels {
		_, ok := stored.ConfigJSON.Labels[k]
		assert.Assert(t, !ok, "holder labels carry %s", k)
	}
	decoded, err := decodeHolder(stored)
	assert.NilError(t, err)
	assert.DeepEqual(t, decoded, h)
	assert.Equal(t, holderRef(decoded), r.resourceRef("net"))
	display, index := holderDisplay(decoded)
	assert.Equal(t, display, "web-2")
	assert.Equal(t, index, 2)
}

func TestResourceRefReplicaName(t *testing.T) {
	ref := resourceRef{Project: "my-proj", WorkDir: "/wd", Command: "web", ScaleIndex: 3}
	assert.Equal(t, ref.replicaName(),
		InstanceName(GenerateName(workdirHash("/wd"), "my-proj", "web"), 3))
}
