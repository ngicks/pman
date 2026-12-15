# cmdman-lifecycle-hooks(5)

## Name

`cmdman-lifecycle-hooks` - commands that run around the create, start, stop,
and remove of a cmdman command

## Synopsis

```text
cmdman create --lifecycle-hooks FILE [flags] -- COMMAND [ARGS...]
cmdman run --lifecycle-hooks FILE [flags] -- COMMAND [ARGS...]
```

## Description

A command can carry lifecycle hooks. Each hook names commands that cmdman runs
before and after the verbs that create, start, stop, and remove the command.
cmdman stores the hooks in the configuration of the command, so every later
verb finds them. `cmdman inspect` shows them under `lifecycle_hooks`.

`cmdman create` and `cmdman run` read the hooks from the file that
`--lifecycle-hooks` names. `-` reads them from standard input. A compose file
sets them with the `hooks` key of a command. See
[cmdman-compose(5)](./cmdman-compose.5.md).

Lifecycle hooks are unrelated to output hooks, which the `default_hooks` key of
the configuration file and the `hooks` key of a frame definition set. Output
hooks react to the terminal sequences a command writes, such as a bell.

## File Format

The file is YAML or JSON. It holds a list of hook items:

```yaml
- name: scratch
  resource: scratch
  create_pre: [mktemp, -d]
  remove_post: [sh, -c, 'rm -rf -- "$CMDMAN_RESOURCE_VALUE"']
- name: notify
  start_post:
    args: [sh, -c, 'echo "$CMDMAN_CMD_NAME up" >> events.log']
    on_error: ignore
```

An item has these fields:

- `name`: required. A hook name uses the characters `A-Z`, `a-z`, `0-9`, `.`,
  `_`, and `-`, has at most 63 characters, and does not start with `.` or `-`.
  The names within one command are unique.
- `resource`: optional resource key. It follows the rules for hook names. See
  [Resources](#resources).
- `create_pre`, `create_post`, `start_pre`, `start_post`, `stop_pre`,
  `stop_post`, `remove_pre`, `remove_post`: the events of the item. An item
  sets at least one event.

An event is either an argv list or a mapping:

```yaml
start_pre: [./prepare, --fast]
start_post:
  args: [./prepare, --check]
  on_error: continue
```

- The argv list form uses `on_error: fail`.
- The mapping form takes `args` and `on_error`. `args` must not be empty.

`args` is argv and is not interpreted as shell source. Use `[sh, -c, CODE]` to
run shell code. cmdman does not interpolate the file: a shell in the hook reads
the variables under [Environment](#environment) at run time.

cmdman ignores an unknown key in an item or in an event mapping. It writes one
warning line per unknown key to standard error, in sorted order. An invalid
item fails the create, and cmdman stores nothing.

## Verbs and Events

Each verb runs the `_pre` event of every item that sets it, then the step of
the verb, then the `_post` event. Items run one after another in the order of
the list.

- `cmdman create` runs `create_pre`, create, `create_post`. `create_pre` runs
  before the command exists.
- `cmdman start` runs `start_pre`, start, `start_post`.
- `cmdman stop` runs `stop_pre`, stop, `stop_post` for a command that is
  starting or running. A command in any other state is stopped already and
  runs no stop hook.
- `cmdman restart` runs the stop hooks of `cmdman stop` and then the start
  hooks of `cmdman start`.
- `cmdman run` runs the create hooks and then the start hooks.
- `cmdman create --replace` and `cmdman run --replace` remove the replaced
  command the way `cmdman rm` does when it has lifecycle hooks: its
  `remove_pre`, removal, `remove_post`, and the stored stop releases run before
  the `create_pre` of the new command. A remove hook that fails under
  `on_error: fail` fails the replace, and after a failed `remove_pre` the old
  command stays. A running or starting command cannot be replaced.
- `cmdman rm` runs `remove_pre`, removal, `remove_post`. `remove_post` runs
  after the command is gone. `rm --force` on a running command stops it without
  the stop hooks. After the removal, `rm` runs the stored `stop_pre` or
  `stop_post` release of every resource the command still holds. See
  [Resources](#resources).
- The compose verbs run the same events through the same paths. See
  [cmdman-compose(5)](./cmdman-compose.5.md).

A restart by `--restart` runs no lifecycle hook.

cmdman removes a command created with `--rm` once its run exits and runs no
lifecycle hook for it. cmdman therefore rejects a create that combines `--rm`
with a hook that declares a `resource` or sets a `stop_pre`, `stop_post`,
`remove_pre`, or `remove_post` event. The error names the hook. `create_*` and
`start_*` events without a resource are allowed with `--rm`.

The TUI
and the mux frames start, stop, and remove commands through the same verbs and
run the hooks too.

## Failure Handling

An event fails when its command exits with a non-zero code or ends without an
exit code. `on_error` decides what a failure does:

- `fail`: the default. The verb fails with an error that names the hook, the
  event, and the command. A failing `_pre` event skips the step of the verb
  and the events after it: a failed `start_pre` leaves the command unstarted,
  and a failed `remove_pre` leaves it in place. A failing `_post` event fails
  the verb after its step has happened.
- `continue`: the verb goes on. cmdman reports the failure as a warning.
- `ignore`: the verb goes on. cmdman reports the failure as ignored. A failed
  release under `ignore` drops the resource value as if the release had
  worked.

`cmdman create` prints the name of a command whose `create_post` failed, since
the command exists. `cmdman run` does not start such a command.

Interrupting the verb stops the hook that runs and fails the verb whatever
`on_error` says.

## Output

The plain verbs write every output line of a hook to standard error, prefixed
with `<command> hook <item>.<event> |`. A failed hook adds one line with its
exit code and the name of the command that keeps its output:

```text
web hook gate.start_pre failed with exit code 3; output kept in web.hook.gate.start_pre (cmdman logs web.hook.gate.start_pre)
```

## Resources

An item with `resource` acquires a resource and stores a value for it. The
resource key is unique within the command. A resource item sets exactly one
acquire event, at most one release event, and no other event. The release
event matches the acquire event:

- An acquire at `create_pre` or `create_post` pairs with a release at
  `remove_pre` or `remove_post`.
- An acquire at `start_pre` or `start_post` pairs with a release at `stop_pre`
  or `stop_post`.

When the acquire event exits with code 0, cmdman takes the last line of its
stdout that is not blank, trims the surrounding white space, and stores the
result as the value. cmdman does not read stderr. Each acquire replaces the
value stored before it.

Both events find the stored value in `CMDMAN_RESOURCE_VALUE`. A release that
exits with code 0 drops the value. A release that fails under `on_error: fail`
or `on_error: continue` keeps the value, and its error names the value.

A command that exits on its own never runs its stop hooks. `cmdman rm`
therefore runs the stored `stop_pre` or `stop_post` release of every resource
the command still holds once the command is gone. The `on_error` stored with
the release decides what its failure does, as it does for the release event
itself.

## Intermediate Commands

The hooks of a command create two kinds of cmdman commands. In the names
below, `<command>` is the name of the command, or its ID when it has no name.

- An exec command runs one event of one item. Its name is
  `<command>.hook.<item>.<event>`. It runs in the working directory of the
  command with the environment of the command, without a PTY, with
  `--restart no` and the `k8s-file` log driver. cmdman removes it when the
  event succeeds and keeps it when the event fails. Read its output with
  `cmdman logs <command>.hook.<item>.<event>`. The next run of the same event
  replaces it. `cmdman rm` of the command removes every exec command of the
  command that is not running.
- A holder keeps one resource value. Its name is `<command>.res.<key>`. cmdman
  never starts it. A holder outlives its command, so a `remove_post` release
  still finds the value.

Intermediates carry the label `cmdman.lifecycle.intermediate`, set to `exec`
or `holder`, and `cmdman.lifecycle.owner`, set to `<command>`. A holder keeps
its value in the label `cmdman.lifecycle.resource.value`. `cmdman ls --all`
lists intermediates like any other command. They run no lifecycle hooks of
their own.

## Environment

A hook command runs with the environment of its command. cmdman adds these
variables:

- `CMDMAN_LIFECYCLE_HOOK_NAME`: the `name` of the item.
- `CMDMAN_LIFECYCLE_HOOK_EVENT`: the event that runs, such as `start_pre`.
- `CMDMAN_RESOURCE_KEY`: the `resource` key. cmdman sets it for a resource item
  only.
- `CMDMAN_RESOURCE_VALUE`: the stored value of the resource, empty when no
  value is stored. cmdman sets it for a resource item only.
- `CMDMAN_DATA_DIR` and `CMDMAN_RUNTIME_DIR`: the directories of the cmdman
  that runs the hook. A `cmdman` started by the hook reaches the same store.
- `CMDMAN_CONF`: the absolute path of the configuration file. cmdman sets it
  when it runs with `--config`.
- `CMDMAN_CMD_ID`, `CMDMAN_CMD_NAME`, and `CMDMAN_CMD_DATA_DIR`: the ID, name,
  and data directory of the exec command. They do not name the command the
  hook belongs to.

The names differ from `CMDMAN_HOOK_EVENT`, `CMDMAN_HOOK_TITLE`, and
`CMDMAN_HOOK_BODY`, which output hooks receive. A hook of a compose replica
also gets the `CMDMAN_COMPOSE_*` variables that
[cmdman-compose(5)](./cmdman-compose.5.md) lists.

## Example

```sh
cat > hooks.yaml <<'EOF'
- name: port
  resource: port
  start_pre: [sh, -c, 'shuf -i 20000-30000 -n 1']
  stop_post: [sh, -c, 'echo "released $CMDMAN_RESOURCE_VALUE" >> ports.log']
EOF
cmdman run --name web --lifecycle-hooks hooks.yaml -- ./web
cmdman stop web
cmdman rm web
```

`start_pre` picks a port before each start and stores it in the holder
`web.res.port`. `stop_post` receives the port in `CMDMAN_RESOURCE_VALUE` after
each stop.

## See Also

[cmdman-create(1)](./cmdman-create.1.md), [cmdman-run(1)](./cmdman-run.1.md),
[cmdman-start(1)](./cmdman-start.1.md), [cmdman-stop(1)](./cmdman-stop.1.md),
[cmdman-restart(1)](./cmdman-restart.1.md), [cmdman-rm(1)](./cmdman-rm.1.md),
[cmdman-compose(5)](./cmdman-compose.5.md), [cmdman(1)](./cmdman.1.md)
