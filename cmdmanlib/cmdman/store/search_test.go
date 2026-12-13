package store

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/ngicks/cmdman/common/model"
	"gotest.tools/v3/assert"
)

type searchFixture struct {
	id, name  string
	createdAt string
	argv      []string
	tty       bool
	scroll    int
	labels    map[string]string
	state     model.EventType
	exitCode  *int
	stateJSON model.CommandState
}

func insertSearchFixture(t *testing.T, st *Store, f searchFixture) {
	t.Helper()
	cfg := &model.CommandConfig{
		Argv:            f.argv,
		Dir:             "/tmp",
		Env:             []string{"PATH=/bin"},
		RestartPolicy:   model.RestartPolicyNo,
		Tty:             f.tty,
		ScrollbackBytes: f.scroll,
		LogDriver:       model.DefaultLogDriver,
		Labels:          f.labels,
		CommandDir:      "/tmp/cmd/" + f.id,
	}
	assert.NilError(t, st.InsertCommandConfig(f.id, f.name, cfg))
	assert.NilError(t, st.InsertCommandState(f.id, model.EventTypeCreated, &model.CommandState{}))
	assert.NilError(t, st.UpdateCommandState(f.id, f.state, f.exitCode, &f.stateJSON))
	_, err := st.DB().Exec(`UPDATE CommandConfig SET CreatedAt = ? WHERE ID = ?`, f.createdAt, f.id)
	assert.NilError(t, err)
}

// seedSearchFixtures inserts web, api, db and bare with ascending CreatedAt.
func seedSearchFixtures(t *testing.T, st *Store) {
	t.Helper()
	for _, f := range []searchFixture{
		{
			id: "web", name: "web", createdAt: "2026-01-01T00:00:01Z",
			argv: []string{"/usr/bin/nginx", "-g", "daemon off;"}, tty: true, scroll: 1000,
			labels: map[string]string{
				"app": "web", "cmdman.compose.project": "shop", `q"uote`: "50%_off",
			},
			state: model.EventTypeRunning,
			stateJSON: model.CommandState{
				MonitorPID: 100, RestartCount: 2, Warnings: []string{"reader_detached"},
			},
		},
		{
			id: "api", name: "api", createdAt: "2026-01-01T00:00:02Z",
			argv: []string{"/usr/bin/api", "--port", "8080"}, scroll: 2000,
			labels: map[string]string{
				"app": "api", "cmdman.compose.project": "shop", "a.b": "dotted",
			},
			state: model.EventTypeExited, exitCode: new(1),
			stateJSON: model.CommandState{
				Error: "boom", Warnings: []string{"force_killed", "survivors_unreaped"},
			},
		},
		{
			id: "db", name: "db", createdAt: "2026-01-01T00:00:03Z",
			argv: []string{"postgres"}, scroll: 1500,
			labels: map[string]string{
				"app": "db", "cmdman.compose.project": "other",
				"hostile": "'; DROP TABLE CommandConfig; --", "$[0]": "brackets",
			},
			state: model.EventTypeExited, exitCode: new(0),
		},
		{
			id: "bare", createdAt: "2026-01-01T00:00:04Z",
			argv: []string{"/bin/true"}, scroll: 1500, state: model.EventTypeCreated,
		},
	} {
		insertSearchFixture(t, st, f)
	}
}

func searchIDs(t *testing.T, st *Store, q SearchQuery) []string {
	t.Helper()
	entries, err := st.SearchCommands(t.Context(), q)
	assert.NilError(t, err)
	ids := []string{}
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

func where(ps ...Predicate) SearchQuery { return SearchQuery{Predicates: ps} }

func TestSearchCommandsPredicates(t *testing.T) {
	st := testStore(t)
	seedSearchFixtures(t, st)

	labels := func(k string) Field { return ConfigField("labels", k) }
	argv := ConfigField("argv")
	scroll := ConfigField("scrollback_bytes")
	state := ColumnField(ColumnState)

	cases := []struct {
		name string
		q    SearchQuery
		want []string
	}{
		{"empty query matches all", SearchQuery{}, []string{"web", "api", "db", "bare"}},

		{"config eq label", where(Eq(labels("app"), "web")), []string{"web"}},
		{
			"config eq dotted label key",
			where(Eq(labels("cmdman.compose.project"), "shop")),
			[]string{"web", "api"},
		},
		{"dotted key is one segment", where(Eq(labels("a.b"), "dotted")), []string{"api"}},
		{
			"two segments do not match a dotted key",
			where(Eq(labels("a").Key("b"), "dotted")),
			[]string{},
		},
		{"key with double quote", where(Eq(labels(`q"uote`), "50%_off")), []string{"web"}},
		{"key with path syntax", where(Eq(labels("$[0]"), "brackets")), []string{"db"}},
		{
			"value with SQL fragment",
			where(Eq(labels("hostile"), "'; DROP TABLE CommandConfig; --")),
			[]string{"db"},
		},
		{"eq bool true", where(Eq(ConfigField("tty"), true)), []string{"web"}},
		{"eq bool false", where(Eq(ConfigField("tty"), false)), []string{"api", "db", "bare"}},
		{"bool never equals number", where(Eq(ConfigField("tty"), 1)), []string{}},
		{"eq number", where(Eq(scroll, 2000)), []string{"api"}},
		{"eq float equals integer", where(Eq(scroll, 2000.0)), []string{"api"}},
		{"text never equals number", where(Eq(scroll, "2000")), []string{}},
		{"eq array element by index", where(Eq(argv.Index(1), "--port")), []string{"api"}},

		{"ne includes absent", where(Ne(labels("app"), "web")), []string{"api", "db", "bare"}},
		{"ne number", where(Ne(scroll, 1500)), []string{"web", "api"}},

		{"exists", where(Exists(labels("app"))), []string{"web", "api", "db"}},
		{"exists object", where(Exists(ConfigField("labels"))), []string{"web", "api", "db"}},
		{"not exists", where(NotExists(labels("app"))), []string{"bare"}},
		{"exists past array end", where(Exists(argv.Index(2))), []string{"web", "api"}},

		{"prefix", where(HasPrefix(argv.Index(0), "/usr/bin/")), []string{"web", "api"}},
		{"prefix is case-sensitive", where(HasPrefix(labels("app"), "WEB")), []string{}},
		{"prefix percent is literal", where(HasPrefix(labels(`q"uote`), "50%")), []string{"web"}},
		{"prefix underscore is literal", where(HasPrefix(labels(`q"uote`), "5_")), []string{}},
		{"prefix wildcard is literal", where(HasPrefix(labels("app"), "*")), []string{}},
		{"prefix skips numbers", where(HasPrefix(scroll, "1")), []string{}},
		{"prefix empty matches strings", where(HasPrefix(labels("app"), "")), []string{
			"web", "api", "db",
		}},

		{"contains", where(Contains(argv.Index(2), "off;")), []string{"web"}},
		{"contains SQL fragment", where(Contains(labels("hostile"), "DROP TABLE")), []string{"db"}},
		{"contains percent is literal", where(Contains(labels("app"), "%")), []string{}},
		{"contains underscore", where(Contains(labels(`q"uote`), "%_o")), []string{"web"}},

		{"lt", where(Lt(scroll, 1500)), []string{"web"}},
		{"le", where(Le(scroll, 1500)), []string{"web", "db", "bare"}},
		{"gt", where(Gt(scroll, 1500)), []string{"api"}},
		{"ge", where(Ge(scroll, 1500)), []string{"api", "db", "bare"}},
		{"ordered compare skips other kind", where(Gt(scroll, "0")), []string{}},
		{"ordered compare on strings", where(Gt(labels("app"), "b")), []string{"web", "db"}},

		{"in", where(In(labels("app"), "web", "db")), []string{"web", "db"}},
		{"in empty matches none", where(In(labels("app"))), []string{}},
		{"in mixed kinds", where(In(scroll, 1000, "2000")), []string{"web"}},

		{"has string element", where(Has(argv, "--port")), []string{"api"}},
		{"has keeps text and number apart", where(Has(argv, 8080)), []string{}},
		{"has needs an array", where(Has(ConfigField("labels"), "web")), []string{}},
		{"has on scalar", where(Has(argv.Index(0), "postgres")), []string{}},

		{"state eq number", where(Eq(StateField("restart_count"), 2)), []string{"web"}},
		{"state gt", where(Gt(StateField("monitor_pid"), 0)), []string{"web"}},
		{"state has", where(Has(StateField("warnings"), "force_killed")), []string{"api"}},
		{"state exists", where(Exists(StateField("error"))), []string{"api"}},
		{"state eq string", where(Eq(StateField("error"), "boom")), []string{"api"}},
		{"state ne", where(Ne(StateField("error"), "boom")), []string{"web", "db", "bare"}},
		{"state not exists", where(NotExists(StateField("error"))), []string{"web", "db", "bare"}},
		{"state prefix", where(HasPrefix(StateField("error"), "bo")), []string{"api"}},
		{
			"state contains",
			where(Contains(StateField("warnings").Index(0), "killed")),
			[]string{"api"},
		},
		{"state lt", where(Lt(StateField("restart_count"), 1)), []string{"api", "db", "bare"}},
		{"state le", where(Le(StateField("restart_count"), 2)), []string{
			"web", "api", "db", "bare",
		}},
		{"state ge", where(Ge(StateField("restart_count"), 2)), []string{"web"}},
		{"state in", where(In(StateField("restart_count"), 2, 5)), []string{"web"}},

		{"column eq typed string", where(Eq(state, model.EventTypeRunning)), []string{"web"}},
		{
			"column in",
			where(In(state, model.EventTypeExited, model.EventTypeCreated)),
			[]string{"api", "db", "bare"},
		},
		{"column ne", where(Ne(state, model.EventTypeExited)), []string{"web", "bare"}},
		{"exit code eq", where(Eq(ColumnField(ColumnExitCode), 1)), []string{"api"}},
		{"exit code exists", where(Exists(ColumnField(ColumnExitCode))), []string{"api", "db"}},
		{"exit code not exists", where(NotExists(ColumnField(ColumnExitCode))), []string{
			"web", "bare",
		}},
		{"exit code le", where(Le(ColumnField(ColumnExitCode), 0)), []string{"db"}},
		{"exit code gt", where(Gt(ColumnField(ColumnExitCode), 0)), []string{"api"}},
		{"id eq", where(Eq(ColumnField(ColumnID), "db")), []string{"db"}},
		{"id prefix", where(HasPrefix(ColumnField(ColumnID), "a")), []string{"api"}},
		{"id contains", where(Contains(ColumnField(ColumnID), "e")), []string{"web", "bare"}},
		{"null name not exists", where(NotExists(ColumnField(ColumnName))), []string{"bare"}},
		{"name eq", where(Eq(ColumnField(ColumnName), "web")), []string{"web"}},
		{
			"created_at ge",
			where(Ge(ColumnField(ColumnCreatedAt), "2026-01-01T00:00:03Z")),
			[]string{"db", "bare"},
		},
		{
			"created_at lt",
			where(Lt(ColumnField(ColumnCreatedAt), "2026-01-01T00:00:02Z")),
			[]string{"web"},
		},

		{
			"predicates are ANDed",
			where(Eq(labels("cmdman.compose.project"), "shop"), Eq(state, model.EventTypeExited)),
			[]string{"api"},
		},
		{
			"any-of group is ORed",
			SearchQuery{AnyOf: [][]Predicate{{Eq(labels("app"), "web"), Eq(labels("app"), "db")}}},
			[]string{"web", "db"},
		},
		{
			"any-of group ANDed with predicates",
			SearchQuery{
				Predicates: []Predicate{Eq(labels("cmdman.compose.project"), "shop")},
				AnyOf: [][]Predicate{
					{Eq(labels("app"), "db"), Eq(state, model.EventTypeExited)},
				},
			},
			[]string{"api"},
		},
		{
			"any-of groups are ANDed",
			SearchQuery{AnyOf: [][]Predicate{
				{Eq(labels("app"), "web"), Eq(labels("app"), "db")},
				{Eq(ConfigField("tty"), true), Eq(ColumnField(ColumnExitCode), 0)},
			}},
			[]string{"web", "db"},
		},
		{
			"in inside any-of group",
			SearchQuery{AnyOf: [][]Predicate{
				{In(labels("app"), "api"), Eq(ConfigField("tty"), true)},
			}},
			[]string{"web", "api"},
		},
		{"empty any-of group matches none", SearchQuery{AnyOf: [][]Predicate{{}}}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.DeepEqual(t, searchIDs(t, st, tc.q), tc.want)
		})
	}
}

func TestSearchCommandsHostileKeysAndValues(t *testing.T) {
	st := testStore(t)

	keys := []string{
		"a.b", `a"b`, `a\b`, "a]b", "a[0]", "$", "$.x", "%", "_", "*", "#", ".", "", " ",
		`"`, `\`, `\"`, `a""b`, "'; DROP TABLE CommandConfig; --", "<&>", "日本",
		"tab\tx", "nl\nx", "nul\x00x", string(rune(0x2028)),
		// A key spelling a JSON escape must not match the character it encodes.
		`\` + "u0041", "A",
	}
	labels := map[string]string{}
	for i, k := range keys {
		labels[k] = fmt.Sprintf("v%d", i)
	}
	insertSearchFixture(t, st, searchFixture{
		id: "hostile", createdAt: "2026-01-01T00:00:01Z", argv: []string{"x"}, scroll: 1,
		labels: labels, state: model.EventTypeRunning,
	})
	insertSearchFixture(t, st, searchFixture{
		id: "values", createdAt: "2026-01-01T00:00:02Z",
		argv: []string{"%_*?[]'\"\\", "x\x00y"}, scroll: 1,
		state: model.EventTypeRunning,
	})

	for i, k := range keys {
		t.Run(fmt.Sprintf("key %q", k), func(t *testing.T) {
			f := ConfigField("labels", k)
			assert.DeepEqual(t, searchIDs(t, st, where(Eq(f, labels[k]))), []string{"hostile"})
			assert.DeepEqual(
				t,
				searchIDs(t, st, where(Eq(f, fmt.Sprintf("v%d", i+1)))),
				[]string{},
			)
			assert.DeepEqual(t, searchIDs(t, st, where(Exists(f))), []string{"hostile"})
		})
	}

	valueCases := []struct {
		name string
		p    Predicate
		want []string
	}{
		{"eq metacharacters", Eq(ConfigField("argv").Index(0), "%_*?[]'\"\\"), []string{"values"}},
		{"prefix metacharacters", HasPrefix(ConfigField("argv").Index(0), "%_*"), []string{
			"values",
		}},
		{"prefix no wildcard", HasPrefix(ConfigField("argv").Index(0), "%x"), []string{}},
		{"contains quote", Contains(ConfigField("argv").Index(0), `'"\`), []string{"values"}},
		{"prefix through NUL", HasPrefix(ConfigField("argv").Index(1), "x\x00y"), []string{
			"values",
		}},
		{"prefix differs after NUL", HasPrefix(ConfigField("argv").Index(1), "x\x00z"), []string{}},
		{"contains after NUL", Contains(ConfigField("argv").Index(1), "\x00y"), []string{"values"}},
		{"has NUL element", Has(ConfigField("argv"), "x\x00y"), []string{"values"}},
	}
	for _, tc := range valueCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.DeepEqual(t, searchIDs(t, st, where(tc.p)), tc.want)
		})
	}

	var count int
	assert.NilError(t, st.DB().QueryRow(`SELECT count(*) FROM CommandConfig`).Scan(&count))
	assert.Equal(t, count, 2)
}

func TestSearchCommandsOrderAndLimit(t *testing.T) {
	st := testStore(t)
	seedSearchFixtures(t, st)

	cases := []struct {
		name string
		q    SearchQuery
		want []string
	}{
		{"default is created_at ascending", SearchQuery{}, []string{"web", "api", "db", "bare"}},
		{"created_at descending", SearchQuery{OrderBy: OrderByCreatedAt, Desc: true}, []string{
			"bare", "db", "api", "web",
		}},
		{"name ascending puts null first", SearchQuery{OrderBy: OrderByName}, []string{
			"bare", "api", "db", "web",
		}},
		{"name descending", SearchQuery{OrderBy: OrderByName, Desc: true}, []string{
			"web", "db", "api", "bare",
		}},
		{"id ascending", SearchQuery{OrderBy: OrderByID}, []string{"api", "bare", "db", "web"}},
		{"id descending", SearchQuery{OrderBy: OrderByID, Desc: true}, []string{
			"web", "db", "bare", "api",
		}},
		{"limit", SearchQuery{Limit: 2}, []string{"web", "api"}},
		{"limit and offset", SearchQuery{Limit: 2, Offset: 1}, []string{"api", "db"}},
		{"offset without limit", SearchQuery{Offset: 3}, []string{"bare"}},
		{"offset past end", SearchQuery{Offset: 10}, []string{}},
		{
			"limit applies after filter and order",
			SearchQuery{
				Predicates: []Predicate{Exists(ConfigField("labels"))},
				OrderBy:    OrderByName,
				Limit:      1,
			},
			[]string{"api"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.DeepEqual(t, searchIDs(t, st, tc.q), tc.want)
		})
	}
}

func TestSearchCommandsTiesBreakByID(t *testing.T) {
	st := testStore(t)
	for _, id := range []string{"c", "a", "b"} {
		insertSearchFixture(t, st, searchFixture{
			id: id, createdAt: "2026-01-01T00:00:00Z", argv: []string{"x"}, scroll: 1,
			state: model.EventTypeRunning,
		})
	}
	assert.DeepEqual(t, searchIDs(t, st, SearchQuery{}), []string{"a", "b", "c"})
	assert.DeepEqual(t, searchIDs(t, st, SearchQuery{Desc: true}), []string{"a", "b", "c"})
}

func TestSearchCommandsDecodesEntries(t *testing.T) {
	st := testStore(t)
	seedSearchFixtures(t, st)

	entries, err := st.SearchCommands(
		t.Context(),
		where(Eq(ColumnField(ColumnID), "api")),
	)
	assert.NilError(t, err)
	assert.Equal(t, len(entries), 1)
	e := entries[0]
	assert.Equal(t, e.Name, "api")
	assert.Equal(t, e.CreatedAt, "2026-01-01T00:00:02Z")
	assert.Equal(t, e.State, model.EventTypeExited)
	assert.Assert(t, e.ExitCode != nil)
	assert.Equal(t, *e.ExitCode, 1)
	assert.Equal(t, e.ConfigJSON.Labels["a.b"], "dotted")
	assert.DeepEqual(t, e.StateJSON.Warnings, []string{"force_killed", "survivors_unreaped"})

	entries, err = st.SearchCommands(t.Context(), where(Eq(ColumnField(ColumnID), "bare")))
	assert.NilError(t, err)
	assert.Equal(t, entries[0].Name, "")
	assert.Assert(t, entries[0].ExitCode == nil)
}

func TestSearchQueryValidate(t *testing.T) {
	cases := []struct {
		name string
		q    SearchQuery
	}{
		{"unset field", where(Eq(Field{}, "x"))},
		{"empty config path", where(Eq(ConfigField(), "x"))},
		{"empty state path", where(Exists(StateField()))},
		{"unknown column", where(Eq(ColumnField("bogus"), "x"))},
		{"column with extra segment", where(Eq(ColumnField(ColumnName).Key("x"), "x"))},
		{"column with index", where(Eq(ColumnField(ColumnName).Index(0), "x"))},
		{"unknown document", where(Exists(Field{doc: "other"}.Key("x")))},
		{"negative index", where(Exists(ConfigField("argv").Index(-1)))},
		{"invalid UTF-8 key", where(Exists(ConfigField("labels", "\xff")))},
		{"unknown operator", where(Predicate{Field: ConfigField("dir"), Op: "like", Value: "x"})},
		{"empty operator", where(Predicate{Field: ConfigField("dir"), Value: "x"})},
		{"has on column", where(Has(ColumnField(ColumnID), "x"))},
		{"eq nil", where(Eq(ConfigField("dir"), nil))},
		{"eq slice", where(Eq(ConfigField("argv"), []string{"x"}))},
		{"eq map", where(Eq(ConfigField("labels"), map[string]string{}))},
		{"eq pointer", where(Eq(ConfigField("dir"), new(string)))},
		{"eq NaN", where(Eq(ConfigField("scrollback_bytes"), math.NaN()))},
		{"eq infinity", where(Eq(ConfigField("scrollback_bytes"), math.Inf(1)))},
		{"eq custom JSON encoding", where(Eq(ConfigField("stop_timeout"), model.Duration(1)))},
		{"eq invalid UTF-8 value", where(Eq(ConfigField("dir"), "\xff"))},
		{"eq with values", where(Predicate{
			Field: ConfigField("dir"), Op: OpEq, Value: "x", Values: []any{"y"},
		})},
		{"prefix number", where(Predicate{Field: ConfigField("dir"), Op: OpPrefix, Value: 1})},
		{"contains bool", where(Predicate{Field: ConfigField("dir"), Op: OpContains, Value: true})},
		{"lt bool", where(Lt(ConfigField("tty"), true))},
		{"exists with value", where(Predicate{Field: ConfigField("dir"), Op: OpExists, Value: 1})},
		{"not exists with values", where(Predicate{
			Field: ConfigField("dir"), Op: OpNotExists, Values: []any{},
		})},
		{"in with value", where(Predicate{
			Field: ConfigField("dir"), Op: OpIn, Value: "x", Values: []any{"x"},
		})},
		{"in with bad element", where(In(ConfigField("dir"), "x", nil))},
		{"invalid predicate in any-of", SearchQuery{AnyOf: [][]Predicate{{Eq(Field{}, "x")}}}},
		{"unknown order key", SearchQuery{OrderBy: "state"}},
		{"negative limit", SearchQuery{Limit: -1}},
		{"negative offset", SearchQuery{Offset: -1}},
	}
	st := testStore(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.q.Validate()
			assert.Assert(t, errors.Is(err, ErrInvalidSearchQuery), "got %v", err)
			_, err = st.SearchCommands(t.Context(), tc.q)
			assert.Assert(t, errors.Is(err, ErrInvalidSearchQuery), "got %v", err)
		})
	}
}

func TestSearchQueryValidateAccepts(t *testing.T) {
	type named string
	for _, q := range []SearchQuery{
		{},
		where(Eq(ConfigField("dir"), named("x"))),
		where(Eq(ConfigField("scrollback_bytes"), uint8(1))),
		where(Eq(ConfigField("scrollback_bytes"), float32(1.5))),
		where(In(ConfigField("dir"))),
		where(Exists(ConfigField("labels", ""))),
		{AnyOf: [][]Predicate{{}}},
		{OrderBy: OrderByName, Desc: true, Limit: 1, Offset: 1},
	} {
		assert.NilError(t, q.Validate())
	}
}

func TestFieldJSONPath(t *testing.T) {
	cases := []struct {
		f    Field
		want string
	}{
		{ConfigField("dir"), `$."dir"`},
		{ConfigField("labels", "cmdman.compose.project"), `$."labels"."cmdman.compose.project"`},
		{ConfigField("argv").Index(0), `$."argv"[0]`},
		{ConfigField("labels", `a"b\c`), `$."labels"."a\"b\\c"`},
		{ConfigField("labels", "<&>"), `$."labels"."<&>"`},
		{ConfigField("labels", "[0]"), `$."labels"."[0]"`},
		{ConfigField("labels", ""), `$."labels".""`},
		{ColumnField(ColumnExitCode), `$."exit_code"`},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.f.jsonPath(), tc.want)
	}
}

func TestFieldExtensionDoesNotAlias(t *testing.T) {
	base := ConfigField("labels")
	a := base.Key("a")
	b := base.Key("b")
	assert.Equal(t, a.jsonPath(), `$."labels"."a"`)
	assert.Equal(t, b.jsonPath(), `$."labels"."b"`)
	assert.Equal(t, base.jsonPath(), `$."labels"`)
}
