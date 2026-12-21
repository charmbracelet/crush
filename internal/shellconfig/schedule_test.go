package shellconfig

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScheduleAdd(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "standup.sh")
	data, err := LoadShellConfig(t.Context(), path, []byte(`schedule add standup \
  --cron "0 9 * * 1-5" \
  --command 'git fetch --quiet' \
  --prompt 'Summarize $(git log --oneline -5)' \
  --timeout 120 \
  --env TEAM core \
  --disabled false`), nil)
	require.NoError(t, err)
	require.JSONEq(t, `{"schedules":{"standup":{
		"cron":"0 9 * * 1-5",
		"command":"git fetch --quiet",
		"prompt":"Summarize $(git log --oneline -5)",
		"timeout":120,
		"env":{"TEAM":"core"},
		"disabled":false,
		"source":`+quote(path)+`,
		"prompt_source":`+quote(path)+`}}}`, string(data))
}

func TestScheduleAddEveryAndClear(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `schedule add s --every 30m --prompt hi
schedule add s --cron @daily --every ""`)
	s := result["schedules"].(map[string]any)["s"].(map[string]any)
	require.Equal(t, "", s["every"])
	require.Equal(t, "@daily", s["cron"])
	require.Equal(t, "hi", s["prompt"])
}

func TestScheduleAddRecordsSourcesForWhatItSets(t *testing.T) {
	t.Parallel()

	for script, want := range map[string][]string{
		`schedule add s --every 2h --timeout 5 --disabled true`: nil,
		`schedule add s --cron @hourly --env A B`:               nil,
		`schedule add s --prompt hi`:                            {"prompt_source"},
		`schedule add s --command date`:                         {"source"},
		`schedule add s --command date --prompt hi`:             {"source", "prompt_source"},
	} {
		s := loadScript(t, script)["schedules"].(map[string]any)["s"].(map[string]any)
		require.Equal(t, want, sourceKeys(s), script)
	}
}

// sourceKeys lists which of an entry's command and prompt record the script
// that set them.
func sourceKeys(entry map[string]any) []string {
	var keys []string
	for _, key := range []string{"source", "prompt_source"} {
		if _, ok := entry[key]; ok {
			keys = append(keys, key)
		}
	}
	return keys
}

func TestScheduleRejectsBadFlags(t *testing.T) {
	t.Parallel()

	for script, want := range map[string]string{
		`schedule add s --bogus x`:                   "schedule add: unknown flag --bogus",
		`schedule add s --every 1day`:                `schedule: --every expects a duration like 30s or 5m, got "1day"`,
		`schedule add s --cron "0 25 * * *"`:         `schedule add: --cron "0 25 * * *": hour: 25 is outside 0-23`,
		`schedule add s --cron "at nine"`:            "expected 5 fields",
		`schedule add s --cron`:                      "schedule: --cron requires a value",
		`schedule start s`:                           `schedule: unknown subcommand "start" (expected add or remove)`,
		`schedule add`:                               "usage: schedule add <name>",
		`schedule add s --disabled sometimes`:        `schedule: --disabled expects true/false, got "sometimes"`,
		`schedule add s --env ONLY_KEY`:              "schedule: --env requires a key and value",
		`schedule add s --timeout 1.5 --cron @daily`: `schedule: --timeout expects an integer, got "1.5"`,
	} {
		require.ErrorContains(t, loadScriptErr(t, script), want, script)
	}
}

func TestScheduleRemove(t *testing.T) {
	t.Parallel()

	result := loadScript(t, `schedule add a --every 1h --prompt a
schedule add b --every 1h --prompt b
schedule rm a`)
	schedules := result["schedules"].(map[string]any)
	require.NotContains(t, schedules, "a")
	require.Contains(t, schedules, "b")
}
