package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mwtrigg/awxctl/internal/fakeawx"
)

// checkLab adds template 9, which defaults to check mode, with or without the
// job type prompt. The launch answer echoes the job type it was sent.
func checkLab(t *testing.T, prompts bool) (*fakeawx.Server, map[string]string) {
	t.Helper()
	srv, env := lab(t, "aap", "operator")
	srv.Add("/job_templates/", map[string]any{"id": 9, "name": "Accounts", "inventory": 2, "job_type": "check"})
	srv.Handle("/job_templates/9/launch/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fakeawx.JSON(w, 200, map[string]any{"ask_job_type_on_launch": prompts, "defaults": map[string]any{"job_type": "check"}})
			return
		}
		var body struct {
			JobType string `json:"job_type"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.JobType == "" {
			body.JobType = "check"
		}
		fakeawx.JSON(w, 201, map[string]any{"id": 42, "status": "pending", "type": "job", "job_type": body.JobType})
	})
	return srv, env
}

func TestLaunchJobType(t *testing.T) {
	for name, c := range map[string]struct {
		args  []string
		sent  string // job_type in the request; "" for none
		warns bool
	}{
		"nothing said":     {nil, "", true},
		"--check":          {[]string{"--check"}, "check", true},
		"--check=false":    {[]string{"--check=false"}, "run", false},
		"--job-type run":   {[]string{"--job-type", "run"}, "run", false},
		"--job-type check": {[]string{"--job-type", "check"}, "check", true},
		"both, agreeing":   {[]string{"--check=false", "--job-type", "run"}, "run", false},
	} {
		for _, format := range []string{"json", "table"} {
			for _, dry := range []bool{true, false} {
				srv, env := checkLab(t, true)
				args := append([]string{"launch", "Accounts", "-o", format}, c.args...)
				if dry {
					args = append(args, "--dry-run")
				}
				out, errOut, code := runCLI(t, env, args...)
				if code != 0 {
					t.Fatalf("%s %v: exit %d %s", name, args, code, errOut)
				}
				if got := strings.Contains(out+errOut, "CHECK RUN"); got != c.warns {
					t.Errorf("%s %s dry=%v: said check run = %v, want %v\n%s%s", name, format, dry, got, c.warns, out, errOut)
				}
				sent := changing(srv)
				if dry {
					if len(sent) != 0 {
						t.Errorf("%s: a dry run sent %+v", name, sent)
					}
					continue
				}
				if len(sent) != 1 {
					t.Fatalf("%s: sent %+v", name, sent)
				}
				body := sent[0].Body
				if c.sent == "" && strings.Contains(body, "job_type") || c.sent != "" && !strings.Contains(body, `"job_type":"`+c.sent+`"`) {
					t.Errorf("%s: sent %s, want job_type %q", name, body, c.sent)
				}
			}
		}
	}
}

func TestLaunchJobTypeRefusals(t *testing.T) {
	srv, env := checkLab(t, false)
	for _, args := range [][]string{{"--check=false"}, {"--job-type", "run"}} {
		_, errOut, code := runCLI(t, env, append([]string{"launch", "Accounts"}, args...)...)
		if code != 5 || !strings.Contains(errOut, "ask_job_type_on_launch") {
			t.Errorf("%v without the prompt: %d %s", args, code, errOut)
		}
	}
	for _, args := range [][]string{{"--job-type", "scan"}, {"--job-type="}, {"--job-type", ""}, {"--check", "--job-type", "run"}} {
		if _, _, code := runCLI(t, env, append([]string{"launch", "Accounts"}, args...)...); code != 5 {
			t.Errorf("%v: exit %d, want 5", args, code)
		}
	}
	if w := changing(srv); len(w) != 0 {
		t.Errorf("a refused launch sent %+v", w)
	}
	// Asking for the template's own default needs no prompt.
	if _, errOut, code := runCLI(t, env, "launch", "Accounts", "--check"); code != 0 {
		t.Errorf("--check on a check template: %d %s", code, errOut)
	}
	// A template that runs needs no prompt to be told to run.
	srv.Add("/job_templates/", map[string]any{"id": 10, "name": "Runs", "inventory": 2, "job_type": "run"})
	srv.Handle("/job_templates/10/launch/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fakeawx.JSON(w, 200, map[string]any{"defaults": map[string]any{"job_type": "run"}})
			return
		}
		fakeawx.JSON(w, 201, map[string]any{"id": 43, "status": "pending", "type": "job", "job_type": "run"})
	})
	if _, errOut, code := runCLI(t, env, "launch", "Runs", "--check=false"); code != 0 {
		t.Errorf("--check=false on a template that runs: %d %s", code, errOut)
	}
}

func TestRelaunchNamesTheJobType(t *testing.T) {
	for jobType, warns := range map[string]bool{"check": true, "run": false} {
		srv, env := lab(t, "aap", "operator")
		srv.Add("/jobs/", map[string]any{"id": 20, "name": "Accounts", "status": "successful", "job_type": jobType})
		srv.Add("/unified_jobs/", map[string]any{"id": 20, "type": "job"})
		srv.Handle("/jobs/20/relaunch/", func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				fakeawx.JSON(w, 200, map[string]any{})
				return
			}
			fakeawx.JSON(w, 201, map[string]any{"id": 44, "status": "pending"}) // no job_type in the answer
		})
		out, errOut, code := runCLI(t, env, "relaunch", "20")
		if code != 0 || !strings.Contains(out, `"job_type": "`+jobType+`"`) && !strings.Contains(out, `"job_type":"`+jobType+`"`) {
			t.Errorf("%s: exit %d, no job_type in the result: %s%s", jobType, code, out, errOut)
		}
		if got := strings.Contains(out, "CHECK RUN"); got != warns {
			t.Errorf("%s: said check run = %v: %s", jobType, got, out)
		}
		if strings.Contains(out, "not changed") {
			t.Errorf("%s: promises that nothing changes: %s", jobType, out)
		}
	}
}
