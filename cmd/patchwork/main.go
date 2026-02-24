// Command patchwork is the CLI for the Patchwork version control system.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/re-cinq/patchwork/pkg/api"
	"github.com/re-cinq/patchwork/pkg/diff"
	"github.com/re-cinq/patchwork/pkg/gitbridge"
	"github.com/re-cinq/patchwork/pkg/grpcapi"
	"github.com/re-cinq/patchwork/pkg/server"
	"github.com/re-cinq/patchwork/pkg/types"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "init":
		cmdInit(args)
	case "status":
		cmdStatus(args)
	case "change":
		cmdChange(args)
	case "version":
		cmdVersion(args)
	case "workspace":
		cmdWorkspace(args)
	case "submit":
		cmdSubmit(args)
	case "queue":
		cmdQueue(args)
	case "watch":
		cmdWatch(args)
	case "log":
		cmdLog(args)
	case "cat":
		cmdCat(args)
	case "diff":
		cmdDiff(args)
	case "land":
		cmdLand(args)
	case "serve":
		cmdServe(args)
	case "rebase":
		cmdRebase(args)
	case "conflicts":
		cmdConflicts(args)
	case "git-bridge":
		cmdGitBridge(args)
	case "config":
		cmdConfig(args)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", cmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`Patchwork — Agent-Native Version Control

Usage: patchwork <command> [arguments]

Repository:
  init                            Initialize a new patchwork repo
  status                          Show current workspace state

Changes:
  change create <title>           Create a new change
  change list                     List all changes
  change show <id>                Show change details with all versions
  change abandon <id>             Mark change as abandoned
  change ready <id>               Mark change as ready for testing

Versioning:
  version create <change> <msg>   Snapshot current work as a new version
  version list <change>           List all versions of a change

Workspaces:
  workspace create <change> [dir] Create a workspace for a change
  workspace list                  List active workspaces
  workspace sync <id>             Sync workspace with the view
  workspace scan <id>             Scan workspace for changes
  workspace destroy <id>          Clean up a workspace

Submit Queue:
  submit <change>                 Submit a change to the queue
  queue                           Show queue status

Operations:
  log [--change <id>] [--path <p>] Show operation log
  cat <view> <path>                Read a file from a view
  diff <change> [--version <n>]    Show diff for a change
  land <change>                    Directly land a change
  rebase <change>                  Rebase a change onto current head
  conflicts <change>               Check for path conflicts

Git Bridge:
  git-bridge refs                 List Git-compatible refs
  git-bridge export <change>      Export change as patches
  git-bridge import <change> ...  Import files into a change
  git-bridge summary              Show bridge status

Server:
  serve [--addr <host:port>] [--grpc-addr <host:port>]
                                  Start the HTTP and gRPC API servers

Configuration:
  config show                     Show current configuration
  config set <key> <value>        Set a configuration value

Events:
  watch                           Stream events for current workspace`)
}

// --- Helpers ---

func findRoot() string {
	dir, _ := os.Getwd()
	for {
		if _, err := os.Stat(filepath.Join(dir, ".patchwork")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func openServer() *server.Server {
	root := findRoot()
	if root == "" {
		fmt.Fprintln(os.Stderr, "Error: not inside a patchwork repository. Run 'patchwork init' first.")
		os.Exit(1)
	}
	srv, err := server.Open(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	return srv
}

func fatal(msg string, args ...any) {
	fmt.Fprintf(os.Stderr, "Error: "+msg+"\n", args...)
	os.Exit(1)
}

// --- Commands ---

func cmdInit(args []string) {
	dir, _ := os.Getwd()
	if len(args) > 0 {
		dir = args[0]
	}

	// Check if already initialized.
	if _, err := os.Stat(filepath.Join(dir, ".patchwork")); err == nil {
		fmt.Println("Already initialized.")
		return
	}

	srv, err := server.Init(dir)
	if err != nil {
		fatal("init: %v", err)
	}
	srv.Close()
	fmt.Printf("Initialized patchwork repository in %s\n", filepath.Join(dir, ".patchwork"))
}

func cmdStatus(args []string) {
	srv := openServer()
	defer srv.Close()

	status := srv.Status()
	fmt.Println("Patchwork Repository Status")
	fmt.Println("===========================")
	fmt.Printf("Root:        %s\n", status["root"])
	fmt.Printf("Log head:    %v\n", status["head"])
	fmt.Printf("Changes:     %v\n", status["changes"])
	fmt.Printf("Views:       %v\n", status["views"])
	fmt.Printf("Workspaces:  %v\n", status["workspaces"])
	fmt.Printf("Queue depth: %v\n", status["queue_depth"])
}

func cmdChange(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: patchwork change <create|list|show|abandon|ready> [args]")
		os.Exit(1)
	}

	subcmd := args[0]
	subargs := args[1:]

	switch subcmd {
	case "create":
		cmdChangeCreate(subargs)
	case "list":
		cmdChangeList(subargs)
	case "show":
		cmdChangeShow(subargs)
	case "abandon":
		cmdChangeAbandon(subargs)
	case "ready":
		cmdChangeReady(subargs)
	default:
		fatal("Unknown change subcommand: %s", subcmd)
	}
}

func cmdChangeCreate(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork change create <title> [--author <name>] [--target <branch>] [--depends-on <id>]")
	}

	title := args[0]
	author := "default"
	target := "main"
	var deps []string

	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--author":
			if i+1 < len(args) {
				author = args[i+1]
				i++
			}
		case "--target":
			if i+1 < len(args) {
				target = args[i+1]
				i++
			}
		case "--depends-on":
			if i+1 < len(args) {
				deps = append(deps, args[i+1])
				i++
			}
		}
	}

	// Generate a change ID from the title.
	id := strings.ToLower(strings.ReplaceAll(title, " ", "-"))
	id = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return -1
	}, id)

	srv := openServer()
	defer srv.Close()

	ch, err := srv.CreateChange(id, title, author, target, deps)
	if err != nil {
		fatal("create change: %v", err)
	}

	fmt.Printf("Created change: %s\n", ch.ID)
	fmt.Printf("  Title:  %s\n", ch.Title)
	fmt.Printf("  Author: %s\n", ch.Author)
	fmt.Printf("  Target: %s\n", ch.Target)
	fmt.Printf("  Status: %s\n", ch.Status)
	if len(deps) > 0 {
		fmt.Printf("  Deps:   %s\n", strings.Join(deps, ", "))
	}
}

func cmdChangeList(args []string) {
	srv := openServer()
	defer srv.Close()

	var statusFilter *types.ChangeStatus
	for i := 0; i < len(args); i++ {
		if args[i] == "--status" && i+1 < len(args) {
			s := types.ChangeStatus(args[i+1])
			statusFilter = &s
			i++
		}
	}

	changes, err := srv.ListChanges(statusFilter)
	if err != nil {
		fatal("list changes: %v", err)
	}

	if len(changes) == 0 {
		fmt.Println("No changes found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tTITLE\tSTATUS\tVER\tAUTHOR\tUPDATED")
	for _, ch := range changes {
		fmt.Fprintf(w, "%s\t%s\t%s\tv%d\t%s\t%s\n",
			ch.ID, ch.Title, ch.Status, ch.CurrentVersion,
			ch.Author, ch.UpdatedAt.Format(time.RFC3339))
	}
	w.Flush()
}

func cmdChangeShow(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork change show <id>")
	}

	srv := openServer()
	defer srv.Close()

	ch, err := srv.GetChange(args[0])
	if err != nil {
		fatal("show change: %v", err)
	}

	fmt.Printf("Change: %s\n", ch.ID)
	fmt.Printf("  Title:   %s\n", ch.Title)
	fmt.Printf("  Author:  %s\n", ch.Author)
	fmt.Printf("  Target:  %s\n", ch.Target)
	fmt.Printf("  Status:  %s\n", ch.Status)
	fmt.Printf("  Version: %d\n", ch.CurrentVersion)
	fmt.Printf("  Created: %s\n", ch.CreatedAt.Format(time.RFC3339))
	fmt.Printf("  Updated: %s\n", ch.UpdatedAt.Format(time.RFC3339))

	if len(ch.Dependencies) > 0 {
		fmt.Printf("  Deps:    %s\n", strings.Join(ch.Dependencies, ", "))
	}

	if ch.Metadata != nil && len(ch.Metadata) > 0 {
		metaJSON, _ := json.MarshalIndent(ch.Metadata, "    ", "  ")
		fmt.Printf("  Meta:    %s\n", string(metaJSON))
	}

	if len(ch.Versions) > 0 {
		fmt.Println("\n  Versions:")
		for _, v := range ch.Versions {
			fmt.Printf("    v%d: %s (%d ops, base_seq=%d)\n",
				v.Number, v.Message, len(v.Operations), v.BaseSeq)
			if v.TestResult != nil {
				fmt.Printf("        test: %s\n", v.TestResult.Status)
			}
		}
	}
}

func cmdChangeAbandon(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork change abandon <id>")
	}

	srv := openServer()
	defer srv.Close()

	if err := srv.UpdateChangeStatus(args[0], types.ChangeStatusAbandoned); err != nil {
		fatal("abandon change: %v", err)
	}
	fmt.Printf("Change %s abandoned.\n", args[0])
}

func cmdChangeReady(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork change ready <id>")
	}

	srv := openServer()
	defer srv.Close()

	if err := srv.UpdateChangeStatus(args[0], types.ChangeStatusReady); err != nil {
		fatal("ready change: %v", err)
	}
	fmt.Printf("Change %s marked as ready.\n", args[0])
}

func cmdVersion(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: patchwork version <create|list> [args]")
		os.Exit(1)
	}

	switch args[0] {
	case "create":
		cmdVersionCreate(args[1:])
	case "list":
		cmdVersionList(args[1:])
	default:
		fatal("Unknown version subcommand: %s", args[0])
	}
}

func cmdVersionCreate(args []string) {
	if len(args) < 2 {
		fatal("Usage: patchwork version create <change-id> <message>")
	}

	changeID := args[0]
	message := strings.Join(args[1:], " ")

	srv := openServer()
	defer srv.Close()

	head, err := srv.Head()
	if err != nil {
		fatal("get head: %v", err)
	}

	// Get all operations for this change's current version.
	ch, err := srv.GetChange(changeID)
	if err != nil {
		fatal("get change: %v", err)
	}

	// Collect operation sequences from the current version.
	var opSeqs []uint64
	if ch.CurrentVersion > 0 && len(ch.Versions) > 0 {
		latest := ch.Versions[len(ch.Versions)-1]
		opSeqs = latest.Operations
	}

	v, err := srv.AddVersion(changeID, head, message, opSeqs)
	if err != nil {
		fatal("create version: %v", err)
	}

	fmt.Printf("Created version %d of %s: %s\n", v.Number, changeID, message)
}

func cmdVersionList(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork version list <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	ch, err := srv.GetChange(args[0])
	if err != nil {
		fatal("get change: %v", err)
	}

	if len(ch.Versions) == 0 {
		fmt.Printf("No versions for change %s.\n", args[0])
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "VER\tMESSAGE\tOPS\tBASE_SEQ\tCREATED")
	for _, v := range ch.Versions {
		fmt.Fprintf(w, "v%d\t%s\t%d\t%d\t%s\n",
			v.Number, v.Message, len(v.Operations), v.BaseSeq,
			v.CreatedAt.Format(time.RFC3339))
	}
	w.Flush()
}

func cmdWorkspace(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: patchwork workspace <create|list|sync|scan|destroy> [args]")
		os.Exit(1)
	}

	switch args[0] {
	case "create":
		cmdWorkspaceCreate(args[1:])
	case "list":
		cmdWorkspaceList(args[1:])
	case "sync":
		cmdWorkspaceSync(args[1:])
	case "scan":
		cmdWorkspaceScan(args[1:])
	case "destroy":
		cmdWorkspaceDestroy(args[1:])
	default:
		fatal("Unknown workspace subcommand: %s", args[0])
	}
}

func cmdWorkspaceCreate(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork workspace create <change-id> [dir] [--agent <name>]")
	}

	changeID := args[0]
	wsID := "ws-" + changeID
	agent := "default"

	dir := filepath.Join(".", ".patchwork", "workspaces", wsID)
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--agent":
			if i+1 < len(args) {
				agent = args[i+1]
				i++
			}
		default:
			if !strings.HasPrefix(args[i], "--") {
				dir = args[i]
			}
		}
	}

	srv := openServer()
	defer srv.Close()

	absDir, _ := filepath.Abs(dir)
	ws, err := srv.CreateWorkspace(wsID, changeID, agent, absDir)
	if err != nil {
		fatal("create workspace: %v", err)
	}

	// Initial sync.
	if err := ws.Sync(); err != nil {
		fatal("initial sync: %v", err)
	}

	fmt.Printf("Created workspace: %s\n", wsID)
	fmt.Printf("  Change:    %s\n", changeID)
	fmt.Printf("  Directory: %s\n", absDir)
	fmt.Printf("  Agent:     %s\n", agent)
}

func cmdWorkspaceList(args []string) {
	srv := openServer()
	defer srv.Close()

	workspaces := srv.ListWorkspaces()
	if len(workspaces) == 0 {
		fmt.Println("No active workspaces.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tCHANGE\tDIR\tAGENT\tFILES")
	for _, ws := range workspaces {
		status := ws.Status()
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%v\n",
			status["id"], status["change_id"],
			status["dir"], status["agent_id"], status["file_count"])
	}
	w.Flush()
}

func cmdWorkspaceSync(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork workspace sync <id>")
	}

	srv := openServer()
	defer srv.Close()

	ws, ok := srv.GetWorkspace(args[0])
	if !ok {
		fatal("workspace not found: %s", args[0])
	}

	if err := ws.Sync(); err != nil {
		fatal("sync: %v", err)
	}
	fmt.Printf("Workspace %s synced.\n", args[0])
}

func cmdWorkspaceScan(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork workspace scan <id>")
	}

	srv := openServer()
	defer srv.Close()

	ws, ok := srv.GetWorkspace(args[0])
	if !ok {
		fatal("workspace not found: %s", args[0])
	}

	ops, err := ws.ScanAndCapture()
	if err != nil {
		fatal("scan: %v", err)
	}

	if len(ops) == 0 {
		fmt.Println("No changes detected.")
		return
	}

	fmt.Printf("Captured %d operations:\n", len(ops))
	for _, op := range ops {
		fmt.Printf("  #%d %s %s\n", op.ID, op.OpType, op.Path)
	}
}

func cmdWorkspaceDestroy(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork workspace destroy <id>")
	}

	srv := openServer()
	defer srv.Close()

	if err := srv.DestroyWorkspace(args[0]); err != nil {
		fatal("destroy workspace: %v", err)
	}
	fmt.Printf("Workspace %s destroyed.\n", args[0])
}

func cmdSubmit(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork submit <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	entry, err := srv.Submit(args[0])
	if err != nil {
		fatal("submit: %v", err)
	}

	fmt.Printf("Submitted change %s (version %d) to the queue.\n", entry.ChangeID, entry.Version)
	fmt.Printf("  Position: %d\n", entry.Position)
	fmt.Printf("  Status:   %s\n", entry.TestStatus)
}

func cmdQueue(args []string) {
	srv := openServer()
	defer srv.Close()

	entries := srv.GetQueueStatus()
	if len(entries) == 0 {
		fmt.Println("Submit queue is empty.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "POS\tCHANGE\tVER\tSTATUS\tENTERED")
	for _, e := range entries {
		fmt.Fprintf(w, "%d\t%s\tv%d\t%s\t%s\n",
			e.Position, e.ChangeID, e.Version, e.TestStatus,
			e.EnteredAt.Format(time.RFC3339))
	}
	w.Flush()
}

func cmdWatch(args []string) {
	srv := openServer()
	// Don't defer close — we want to keep running.

	fmt.Println("Watching for events... (Ctrl+C to stop)")

	ch, cancel := srv.Events.Channel(nil, 100)
	defer cancel()

	for event := range ch {
		data, _ := json.Marshal(event.Data)
		fmt.Printf("[%s] %s: %s\n",
			event.Timestamp.Format(time.RFC3339),
			event.Type,
			string(data))
	}
}

func cmdLog(args []string) {
	srv := openServer()
	defer srv.Close()

	var changeID, path string
	limit := uint64(50)

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--change":
			if i+1 < len(args) {
				changeID = args[i+1]
				i++
			}
		case "--path":
			if i+1 < len(args) {
				path = args[i+1]
				i++
			}
		}
	}

	var ops []*types.Operation
	var err error

	if changeID != "" {
		ch, cerr := srv.GetChange(changeID)
		if cerr != nil {
			fatal("get change: %v", cerr)
		}
		ops, err = srv.OpLog.GetByChange(changeID, ch.CurrentVersion)
	} else if path != "" {
		ops, err = srv.OpLog.GetByPath(path)
	} else {
		head, _ := srv.OpLog.Head()
		start := uint64(1)
		if head > limit {
			start = head - limit + 1
		}
		ops, err = srv.OpLog.GetRange(start, head)
	}

	if err != nil {
		fatal("get ops: %v", err)
	}

	if len(ops) == 0 {
		fmt.Println("No operations found.")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SEQ\tTIME\tAGENT\tCHANGE\tVER\tTYPE\tPATH")
	for _, op := range ops {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\tv%d\t%s\t%s\n",
			op.ID, op.Timestamp.Format("15:04:05"),
			op.AgentID, op.ChangeID, op.Version,
			op.OpType, op.Path)
	}
	w.Flush()
}

func cmdCat(args []string) {
	if len(args) < 2 {
		fatal("Usage: patchwork cat <view-id> <path>")
	}

	srv := openServer()
	defer srv.Close()

	content, err := srv.ReadFile(args[0], args[1])
	if err != nil {
		fatal("read file: %v", err)
	}

	os.Stdout.Write(content)
}

func cmdDiff(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork diff <change-id> [--version <n>]")
	}

	changeID := args[0]
	var version int

	for i := 1; i < len(args); i++ {
		if args[i] == "--version" && i+1 < len(args) {
			fmt.Sscanf(args[i+1], "%d", &version)
			i++
		}
	}

	srv := openServer()
	defer srv.Close()

	ch, err := srv.GetChange(changeID)
	if err != nil {
		fatal("get change: %v", err)
	}

	if ch.CurrentVersion == 0 {
		fmt.Println("No versions yet.")
		return
	}

	ver := ch.CurrentVersion
	if version > 0 {
		ver = uint32(version)
	}

	// Get the operations for this version.
	ops, err := srv.OpLog.GetByChange(changeID, ver)
	if err != nil {
		fatal("get ops: %v", err)
	}

	if len(ops) == 0 {
		fmt.Println("No operations in this version.")
		return
	}

	// For each operation, show the diff.
	for _, op := range ops {
		switch op.OpType {
		case types.OpFileCreate:
			fmt.Printf("--- /dev/null\n+++ b/%s\n", op.Path)
			if op.ContentHash != "" {
				content, err := srv.Blobs.Get(op.ContentHash)
				if err == nil {
					lines := strings.Split(string(content), "\n")
					fmt.Printf("@@ -0,0 +1,%d @@\n", len(lines))
					for _, line := range lines {
						if line != "" {
							fmt.Printf("+%s\n", line)
						}
					}
				}
			}

		case types.OpFileModify:
			// Try to show a real diff if we have the base content.
			if op.ContentHash != "" {
				fmt.Printf("--- a/%s\n+++ b/%s\n", op.Path, op.Path)
				newContent, err := srv.Blobs.Get(op.ContentHash)
				if err != nil {
					fmt.Printf("(content unavailable)\n")
					continue
				}

				// Try to find base content from landed operations.
				baseView := &types.View{
					ID:    "__diff_base__",
					Owner: "diff",
					Base:  types.ViewBase{Type: types.ViewBaseMainAtLatest},
					ConflictPolicy: types.ConflictPolicyLastWrite,
				}
				ft, err := srv.Views.MaterializeView(baseView)
				if err == nil {
					for _, entry := range ft.Entries {
						if entry.Path == op.Path {
							oldContent, err := srv.Blobs.Get(entry.ContentHash)
							if err == nil {
								p := diff.Compute(string(oldContent), string(newContent), 3)
								p.OldName = "a/" + op.Path
								p.NewName = "b/" + op.Path
								fmt.Print(diff.Format(p))
								continue
							}
						}
					}
				}

				// Fallback: show as new content.
				lines := strings.Split(string(newContent), "\n")
				fmt.Printf("@@ modified @@\n")
				for _, line := range lines {
					if line != "" {
						fmt.Printf(" %s\n", line)
					}
				}
			}

		case types.OpFileDelete:
			fmt.Printf("--- a/%s\n+++ /dev/null\n", op.Path)
			fmt.Println("(file deleted)")

		case types.OpFileRename:
			fmt.Printf("rename %s -> %s\n", op.OldPath, op.Path)
		}
		fmt.Println()
	}
}

func cmdLand(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork land <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	changeID := args[0]
	ch, err := srv.GetChange(changeID)
	if err != nil {
		fatal("get change: %v", err)
	}

	if ch.Status == types.ChangeStatusLanded {
		fmt.Printf("Change %s is already landed.\n", changeID)
		return
	}

	if err := srv.LandChange(changeID); err != nil {
		fatal("land: %v", err)
	}
	fmt.Printf("Change %s landed (version %d).\n", changeID, ch.CurrentVersion)
}

func cmdRebase(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork rebase <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	changeID := args[0]
	result, err := srv.RebaseChange(changeID)
	if err != nil {
		fatal("rebase: %v", err)
	}

	fmt.Printf("Rebased change %s: %d operations\n", changeID, len(result.RebasedOps))
	if len(result.Conflicts) > 0 {
		fmt.Printf("\nConflicts detected (%d):\n", len(result.Conflicts))
		for _, c := range result.Conflicts {
			fmt.Printf("  %s: %s\n", c.Path, c.Message)
		}
	} else {
		fmt.Println("No conflicts.")
	}
}

func cmdConflicts(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork conflicts <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	conflicts, err := srv.CheckConflicts(args[0])
	if err != nil {
		fatal("conflicts: %v", err)
	}

	if len(conflicts) == 0 {
		fmt.Println("No conflicts detected.")
		return
	}

	fmt.Printf("Conflicts for %s (%d):\n", args[0], len(conflicts))
	for _, c := range conflicts {
		fmt.Printf("  %s: %s\n", c.Path, c.Message)
	}
}

func cmdGitBridge(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: patchwork git-bridge <refs|export|import> [args]")
		os.Exit(1)
	}

	switch args[0] {
	case "refs":
		cmdGitBridgeRefs()
	case "export":
		cmdGitBridgeExport(args[1:])
	case "import":
		cmdGitBridgeImport(args[1:])
	case "summary":
		cmdGitBridgeSummary()
	default:
		fatal("Unknown git-bridge subcommand: %s", args[0])
	}
}

func cmdGitBridgeRefs() {
	srv := openServer()
	defer srv.Close()

	bridge := gitbridge.New(srv)
	refs, err := bridge.ListRefs()
	if err != nil {
		fatal("list refs: %v", err)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "REF\tCOMMIT")
	for _, ref := range refs {
		shortHash := ref.Target
		if len(shortHash) > 12 {
			shortHash = shortHash[:12]
		}
		fmt.Fprintf(w, "%s\t%s\n", ref.Name, shortHash)
	}
	w.Flush()
}

func cmdGitBridgeExport(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork git-bridge export <change-id>")
	}

	srv := openServer()
	defer srv.Close()

	bridge := gitbridge.New(srv)
	patches, err := bridge.ExportChange(args[0])
	if err != nil {
		fatal("export: %v", err)
	}

	if len(patches) == 0 {
		fmt.Println("No patches to export.")
		return
	}

	for _, p := range patches {
		fmt.Printf("--- %s (%s)\n", p.Path, p.OpType)
		if p.OldPath != "" {
			fmt.Printf("    rename from %s\n", p.OldPath)
		}
		if p.Content != nil {
			fmt.Printf("    %d bytes\n", len(p.Content))
		}
	}
}

func cmdGitBridgeImport(args []string) {
	if len(args) < 1 {
		fatal("Usage: patchwork git-bridge import <change-id> <file1> [file2 ...]")
	}

	changeID := args[0]
	filePaths := args[1:]

	if len(filePaths) == 0 {
		fatal("No files specified to import.")
	}

	srv := openServer()
	defer srv.Close()

	bridge := gitbridge.New(srv)

	files := make(map[string][]byte)
	for _, fp := range filePaths {
		content, err := os.ReadFile(fp)
		if err != nil {
			fatal("read %s: %v", fp, err)
		}
		files[fp] = content
	}

	ops, err := bridge.ImportCommit(changeID, "cli-import", files, nil)
	if err != nil {
		fatal("import: %v", err)
	}

	fmt.Printf("Imported %d operations into change %s.\n", len(ops), changeID)
}

func cmdGitBridgeSummary() {
	srv := openServer()
	defer srv.Close()

	bridge := gitbridge.New(srv)
	summary, err := bridge.Summary()
	if err != nil {
		fatal("summary: %v", err)
	}

	fmt.Println("Git Bridge Summary")
	fmt.Println("==================")
	fmt.Printf("Refs: %v\n", summary["ref_count"])

	if refs, ok := summary["refs"].(map[string]string); ok {
		for name, hash := range refs {
			fmt.Printf("  %s → %s\n", name, hash)
		}
	}
}

func cmdServe(args []string) {
	addr := ":8080"
	grpcAddr := ":9090"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--addr":
			if i+1 < len(args) {
				addr = args[i+1]
				i++
			}
		case "--grpc-addr":
			if i+1 < len(args) {
				grpcAddr = args[i+1]
				i++
			}
		}
	}

	srv := openServer()

	handler := api.NewHandler(srv)

	httpServer := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	// Start gRPC server in background.
	grpcServer := grpcapi.New(srv)
	go func() {
		fmt.Printf("Patchwork gRPC server listening on %s\n", grpcAddr)
		if err := grpcServer.ListenAndServe(grpcAddr); err != nil {
			fmt.Fprintf(os.Stderr, "gRPC server error: %v\n", err)
		}
	}()

	// Graceful shutdown on SIGINT/SIGTERM.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-sigCh
		fmt.Println("\nShutting down...")
		httpServer.Close()
		srv.Close()
	}()

	fmt.Printf("Patchwork HTTP API server listening on %s\n", addr)
	fmt.Println("Endpoints:")
	fmt.Println("  GET    /api/status        - Server status")
	fmt.Println("  POST   /api/ops           - Append operation")
	fmt.Println("  GET    /api/ops           - List operations")
	fmt.Println("  GET    /api/head          - Current log head")
	fmt.Println("  POST   /api/changes       - Create change")
	fmt.Println("  GET    /api/changes       - List changes")
	fmt.Println("  GET    /api/changes/{id}  - Get change")
	fmt.Println("  POST   /api/views         - Create view")
	fmt.Println("  GET    /api/views/{id}/tree - Materialize view")
	fmt.Println("  POST   /api/queue         - Submit to queue")
	fmt.Println("  GET    /api/events        - SSE event stream")
	fmt.Println("  POST   /api/blobs         - Store blob")
	fmt.Println()
	fmt.Printf("gRPC: patchwork.v1.PatchworkService on %s\n", grpcAddr)
	fmt.Println()

	if err := httpServer.ListenAndServe(); err != http.ErrServerClosed {
		fatal("serve: %v", err)
	}
}

func cmdConfig(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "Usage: patchwork config <show|set> [args]")
		os.Exit(1)
	}

	switch args[0] {
	case "show":
		cmdConfigShow()
	case "set":
		cmdConfigSet(args[1:])
	default:
		fatal("Unknown config subcommand: %s", args[0])
	}
}

func cmdConfigShow() {
	srv := openServer()
	defer srv.Close()

	fmt.Println("Patchwork Configuration")
	fmt.Println("=======================")
	fmt.Printf("Root: %s\n", srv.Root)

	// Show queue config if available.
	if srv.Queue != nil {
		fmt.Println("\nSubmit Queue:")
		fmt.Printf("  Test command: (configured)\n")
	} else {
		fmt.Println("\nSubmit Queue: not configured")
		fmt.Println("  Use 'patchwork config set test-cmd \"<command>\"' to configure")
	}
}

func cmdConfigSet(args []string) {
	if len(args) < 2 {
		fatal("Usage: patchwork config set <key> <value>")
	}

	key := args[0]
	value := strings.Join(args[1:], " ")

	srv := openServer()
	defer srv.Close()

	switch key {
	case "test-cmd":
		srv.SetupQueue(server.QueueConfig{
			TestCmd: value,
		})
		fmt.Printf("Test command set to: %s\n", value)
	default:
		fatal("Unknown config key: %s\nAvailable keys: test-cmd", key)
	}
}
