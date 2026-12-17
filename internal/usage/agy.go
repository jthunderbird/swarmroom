package usage

// ---- Antigravity (agy) ----
//
// agy's limits are per model group (Gemini; Claude and GPT), each with a 5 hour and a weekly
// window (free plans: weekly only). `agy usage --json` (agy 1.5.22 and later) reports them with
// the computer's own login; its JSON fields are not documented, so agyWindows reads them
// tolerantly: any object with an amount left (or used) counts as a window, named from its bucket
// or group and the keys above it. The status line's quota (bucket ids such as "gemini-weekly",
// remaining_fraction, reset_time, reset_in_seconds) is the shape it was written against.

import (
	"context"
	"encoding/json"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jthunderbird/swarmroom/internal/hosts"
)

var (
	agyAt     time.Time
	agyW      []Window
	agyPlan   string
	agySigned bool
)

// agyUsage runs `agy usage --json`, at most every three minutes (it asks Google).
func agyUsage(ctx context.Context, bin string) (ws []Window, plan string, signedIn bool) {
	mu.Lock()
	if time.Since(agyAt) < 3*time.Minute {
		defer mu.Unlock()
		return agyW, agyPlan, agySigned
	}
	mu.Unlock()
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, bin, "usage", "--json")
	hosts.Background(cmd)
	out, err := cmd.CombinedOutput()
	signedIn = !strings.Contains(strings.ToLower(string(out)), "sign in")
	if err == nil || signedIn {
		ws, plan = agyWindows(out, time.Now())
	}
	mu.Lock()
	agyAt, agyW, agyPlan, agySigned = time.Now(), ws, plan, signedIn
	mu.Unlock()
	return ws, plan, signedIn
}

var (
	agyRemainKey = regexp.MustCompile(`(?i)^(remaining_?fraction|remaining_?percent(age)?|percent_?remaining|remaining)$`)
	agyUsedKey   = regexp.MustCompile(`(?i)^(used_?fraction|used_?percent(age)?|percent_?used|usage_?fraction|used)$`)
	agyResetKey  = regexp.MustCompile(`(?i)^(reset_?time|resets?_?at|quota_?reset_?time|next_?reset(_?time)?)$`)
	agyResetIn   = regexp.MustCompile(`(?i)^(reset_?in_?seconds|resets?_?in(_?seconds)?)$`)
	agyNameKey   = regexp.MustCompile(`(?i)^(bucket_?id|bucket|bucket_?name|id|name|label|title|window|limit|period|group|group_?name|model_?group|display_?name)$`)
	agyPlanKey   = regexp.MustCompile(`(?i)^(plan|tier|plan_?name|subscription|user_?tier)$`)
)

// agyWindows reads the windows out of agy's JSON (the first JSON value in out).
func agyWindows(out []byte, now time.Time) ([]Window, string) {
	i := strings.IndexAny(string(out), "{[")
	if i < 0 {
		return nil, ""
	}
	var v any
	if json.NewDecoder(strings.NewReader(string(out[i:]))).Decode(&v) != nil {
		return nil, ""
	}
	var ws []Window
	plan := ""
	seen := map[string]bool{}
	var walk func(v any, ctx []string)
	walk = func(v any, ctx []string) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e, ctx)
			}
		case map[string]any:
			names := append([]string{}, ctx...)
			var remain, used float64 = -1, -1
			var reset int64
			for k, e := range x {
				switch {
				case agyNameKey.MatchString(k):
					if s, ok := e.(string); ok {
						names = append(names, s)
					}
				case agyPlanKey.MatchString(k):
					if s, ok := e.(string); ok && plan == "" {
						plan = s
					}
				case agyRemainKey.MatchString(k):
					remain = fraction(e, k)
				case agyUsedKey.MatchString(k):
					used = fraction(e, k)
				case agyResetKey.MatchString(k):
					reset = unixOf(e)
				case agyResetIn.MatchString(k):
					if n, ok := e.(float64); ok && n > 0 {
						reset = now.Unix() + int64(n)
					}
				}
			}
			if remain >= 0 || used >= 0 {
				pct := used * 100
				if remain >= 0 {
					pct = (1 - remain) * 100
				}
				name := strings.Join(names, " ")
				w := Window{Group: agyGroup(name), Label: agyLabel(name, reset, now), Pct: math.Max(0, math.Min(100, math.Round(pct*10)/10)), ResetsAt: reset}
				if k := w.Group + "|" + w.Label; !seen[k] {
					seen[k] = true
					ws = append(ws, w)
				}
			}
			for k, e := range x {
				if _, ok := e.(map[string]any); ok {
					walk(e, append(names, k))
				} else if _, ok := e.([]any); ok {
					walk(e, append(names, k))
				}
			}
		}
	}
	walk(v, nil)
	sort.SliceStable(ws, func(i, j int) bool {
		if ws[i].Group != ws[j].Group {
			return groupRank(ws[i].Group) < groupRank(ws[j].Group)
		}
		return labelRank(ws[i].Label) < labelRank(ws[j].Label)
	})
	return ws, plan
}

// fraction reads an amount as a fraction of 1: percentages (a key saying so, or above 1) are
// divided by 100.
func fraction(e any, key string) float64 {
	var n float64
	switch x := e.(type) {
	case float64:
		n = x
	case string:
		s := strings.TrimSuffix(strings.TrimSpace(x), "%")
		if err := json.Unmarshal([]byte(s), &n); err != nil {
			return -1
		}
		if strings.HasSuffix(strings.TrimSpace(x), "%") {
			return n / 100
		}
	default:
		return -1
	}
	if strings.EqualFold(key, "remaining") && n > 1 {
		return -1 // a count left, not a share: nothing to make a percentage of
	}
	if strings.Contains(strings.ToLower(key), "percent") || n > 1 {
		n /= 100
	}
	return n
}

func unixOf(e any) int64 {
	switch x := e.(type) {
	case string:
		for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05Z07:00", "2006-01-02T15:04:05"} {
			if t, err := time.Parse(l, x); err == nil {
				return t.Unix()
			}
		}
	case float64:
		if x > 1e12 {
			return int64(x / 1000)
		}
		return int64(x)
	}
	return 0
}

// agyGroup names the model group a window belongs to.
func agyGroup(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "gemini"):
		return "Gemini"
	case strings.Contains(n, "claude"), strings.Contains(n, "gpt"), strings.Contains(n, "anthropic"), strings.Contains(n, "openai"), strings.Contains(n, "third"):
		return "Claude/GPT"
	}
	return ""
}

// agyLabel says which window it is: its name if it tells, else how far off its reset is.
func agyLabel(name string, reset int64, now time.Time) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "week"), strings.Contains(n, "7d"), strings.Contains(n, "7_d"):
		return "7d"
	case strings.Contains(n, "5h"), strings.Contains(n, "5_h"), strings.Contains(n, "five"), strings.Contains(n, "hour"):
		return "5h"
	case strings.Contains(n, "day"), strings.Contains(n, "24h"):
		return "1d"
	}
	if reset > 0 && reset-now.Unix() <= 5*3600 {
		return "5h"
	}
	return "7d"
}

func groupRank(g string) int {
	switch g {
	case "Gemini":
		return 0
	case "Claude/GPT":
		return 1
	}
	return 2
}

func labelRank(l string) int {
	switch l {
	case "5h":
		return 0
	case "1d":
		return 1
	}
	return 2
}
