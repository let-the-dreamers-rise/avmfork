// Command avmfork-difftest replays recent transaction groups from a real
// network through avmfork and through the network's own algod, and reports
// whether the simulate results are identical. See package difftest.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/algorand/go-algorand/data/basics"
	"github.com/algorand/go-algorand/data/transactions"
	"github.com/algorand/go-algorand/protocol"

	"github.com/let-the-dreamers-rise/avmfork/difftest"
)

func main() {
	upstream := flag.String("upstream", "https://mainnet-api.algonode.cloud", "algod URL of the reference node")
	token := flag.String("token", "", "API token for the reference node")
	blocks := flag.Int("blocks", 20, "number of recent blocks to sample")
	perBlock := flag.Int("per-block", 5, "maximum groups to replay per block (0 = all)")
	appOnly := flag.Bool("app-calls-only", false, "only replay groups containing an app call")
	commit := flag.Bool("commit", false, "also send each matching group to the fork as real transactions and compare the committed results")
	out := flag.String("out", "difftest-out", "directory for the report and any mismatches")
	flag.Parse()

	t, err := difftest.New(*upstream, *token)
	if err != nil {
		fatal(err)
	}
	t.CheckCommit = *commit
	latest, err := t.Remote.LatestRound()
	if err != nil {
		fatal(err)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fatal(err)
	}
	// The comparison is only meaningful when both sides run the same
	// go-algorand release; print the reference node's so that a red run
	// after a network upgrade says so at the top.
	upBuild := upstreamBuild(*upstream, *token)
	fmt.Printf("upstream algod build: %s (avmfork links the go-algorand release pinned in the Makefile)\n", upBuild)
	start := time.Now()
	var cases []difftest.Case
	counts := map[difftest.Outcome]int{}
	tally := map[string]int{}
	for r := latest - basics.Round(*blocks) + 1; r <= latest; r++ {
		blk, err := t.Remote.Block(r)
		if err != nil {
			fatal(err)
		}
		groups, err := difftest.Groups(blk)
		if err != nil {
			fatal(err)
		}
		n := 0
		for gi, g := range groups {
			if *perBlock > 0 && n >= *perBlock {
				break
			}
			if *appOnly && !hasAppCall(g) {
				continue
			}
			prepared, err := difftest.Prepare(g, []byte(fmt.Sprintf("|avmfork-difftest %d.%d", r, gi)))
			if err != nil {
				counts[difftest.Skipped]++
				continue
			}
			n++
			c := t.Compare(prepared, r)
			counts[c.Outcome]++
			if c.Outcome == difftest.Match {
				if c.Failed {
					tally["match-failed-on-both"]++
				} else {
					tally["match-succeeded"]++
					if c.AppCalls > 0 {
						tally["match-succeeded-with-app-calls"]++
					}
				}
			}
			if c.Commit != "" {
				tally["commit-"+string(c.Commit)]++
			}
			if c.Outcome == difftest.Mismatch || c.Commit == difftest.Mismatch || c.Commit == difftest.Errored {
				name := filepath.Join(*out, fmt.Sprintf("mismatch-%d-%d.json", r, gi))
				b, _ := json.MarshalIndent(c, "", "  ")
				os.WriteFile(name, b, 0o644)
			}
			c.Upstream, c.Fork = nil, nil
			cases = append(cases, c)
			commitNote := ""
			if c.Commit != "" {
				commitNote = fmt.Sprintf(" [commit: %s %s]", c.Commit, c.CommitDetail)
			}
			fmt.Printf("round %d group %d (%s): %s %s%s\n", r, gi, strings.Join(c.Types, ","), c.Outcome, c.Detail, commitNote)
		}
	}
	report := map[string]any{
		"upstream":       *upstream,
		"upstream-build": upBuild,
		"started":        start.UTC().Format(time.RFC3339),
		"duration-sec":   int(time.Since(start).Seconds()),
		"blocks":         fmt.Sprintf("%d-%d", latest-basics.Round(*blocks)+1, latest),
		"counts":         counts,
		"tally":          tally,
		"cases":          cases,
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(filepath.Join(*out, "report.json"), b, 0o644); err != nil {
		fatal(err)
	}
	fmt.Printf("\nmatch %d, mismatch %d, known-limit %d, stale %d, error %d, skipped %d\n",
		counts[difftest.Match], counts[difftest.Mismatch], counts[difftest.KnownLimit], counts[difftest.Stale], counts[difftest.Errored], counts[difftest.Skipped])
	fmt.Printf("of the matches: %d succeeded (%d with app calls), %d failed on both sides\n",
		tally["match-succeeded"], tally["match-succeeded-with-app-calls"], tally["match-failed-on-both"])
	if *commit {
		fmt.Printf("commit path: match %d, mismatch %d, error %d\n",
			tally["commit-match"], tally["commit-mismatch"], tally["commit-error"])
	}
	if counts[difftest.Mismatch] > 0 || counts[difftest.Errored] > 0 || tally["commit-mismatch"] > 0 || tally["commit-error"] > 0 {
		os.Exit(1)
	}
}

// upstreamBuild returns the reference node's algod version from GET
// /versions, as "major.minor.patch channel", or a note saying why not.
func upstreamBuild(url, token string) string {
	req, err := http.NewRequest(http.MethodGet, strings.TrimRight(url, "/")+"/versions", nil)
	if err != nil {
		return "unknown: " + err.Error()
	}
	if token != "" {
		req.Header.Set("X-Algo-API-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "unknown: " + err.Error()
	}
	defer resp.Body.Close()
	var v struct {
		Build struct {
			Major   int    `json:"major"`
			Minor   int    `json:"minor"`
			Build   int    `json:"build_number"`
			Channel string `json:"channel"`
			Commit  string `json:"commit_hash"`
		} `json:"build"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&v) != nil {
		return fmt.Sprintf("unknown (HTTP %d)", resp.StatusCode)
	}
	return fmt.Sprintf("%d.%d.%d-%s (commit %s)", v.Build.Major, v.Build.Minor, v.Build.Build, v.Build.Channel, v.Build.Commit)
}

func hasAppCall(g []transactions.SignedTxn) bool {
	for _, s := range g {
		if s.Txn.Type == protocol.ApplicationCallTx {
			return true
		}
	}
	return false
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "avmfork-difftest:", err)
	os.Exit(2)
}
