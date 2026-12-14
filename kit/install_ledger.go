package kit

// install_ledger.go — persistent record of host deploys.
//
// Every `charly deploy add host …` writes structured records to the ledger so a
// later `charly deploy del host …` can reverse the exact operations. The ledger
// lives in the `ledger:` section of the PER-HOST charly.yml
// (~/.config/charly/charly.yml) — the single home for local system state
// (deployments under `deploy:`, install records under `ledger:`, local system
// info under `system:`, cache status under `cache:`). There is one file, one
// schema, one validation path — no per-deploy JSON files under
// ~/.config/charly/installed/.
//
// Refcounting lives in the candy records: `deployed_by` is the set of deploy IDs
// that include this candy. Uninstalling one deploy decrements the set; only when
// it becomes empty does the candy's steps actually reverse.
//
// This file implements I/O (read/write/lock) and ledger-shape types. The actual
// reverse-execution logic lives in deploy_host_helpers.go.

import (
	"context"
	"fmt"
	"github.com/opencharly/spec/perhost"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/opencharly/spec/spec"
	"go.yaml.in/yaml/v4"
)

// LedgerPaths describes where the ledger lives. The ledger is the `ledger:`
// section of the per-host charly.yml. Extracted so tests can redirect to a temp
// file.
//
// There is no per-deploy JSON-file layout under ~/.config/charly/installed/.
// A consumer that still expects one fails to COMPILE against this shape — a loud
// failure, never a silent wrong answer.
type LedgerPaths struct {
	ConfigFile string // the per-host charly.yml path
	LockFile   string // the advisory lock path
}

// DefaultLedgerPaths returns the canonical paths anchored at the per-host
// charly.yml (~/.config/charly/charly.yml, honoring the CHARLY_DEPLOY_CONFIG
// override).
func DefaultLedgerPaths() (*LedgerPaths, error) {
	path, err := spec.DefaultDeployConfigPath()
	if err != nil {
		return nil, fmt.Errorf("DefaultLedgerPaths: %w", err)
	}
	return &LedgerPaths{
		ConfigFile: path,
		LockFile:   path + ".lock",
	}, nil
}

// Ensure creates the config directory if missing.
func (p *LedgerPaths) Ensure() error {
	return os.MkdirAll(filepath.Dir(p.ConfigFile), 0o755)
}

// ---------------------------------------------------------------------------
// Flock — serialize concurrent charly deploy sessions.
// ---------------------------------------------------------------------------

// LedgerLock is an acquired advisory lock on the ledger. Call Release() when
// done. Panic-safe via defer.
type LedgerLock struct {
	release func() error
}

// LedgerTxLockPath returns the LEDGER TRANSACTION lock path for one LedgerPaths: the
// config path + ".ledger.lock". This is NOT paths.LockFile, and the separation is load-bearing
// (the deploy-del self-deadlock, RCA 2026-09-07): paths.LockFile guards the per-host charly.yml
// read-modify-write — the SAME brief exclusion every writer of that FILE shares (mutateLedger here,
// deploykit.MutateDeployConfig/SaveDeployConfig, spec/refs GitClient.save's cache section), all of
// them now through spec/perhost's one lock, read and atomic write.
// The ledger TRANSACTION lock is a different logical resource: the deploy-del/add transaction
// bracket (resolve → members-down → node-del-dispatch) holds it for the WHOLE operation —
// minutes, network fetches included. Collapsing both onto charly.yml.lock made every in-process
// nested config RMW under a transaction hold contend with the holder's own fd (flock is
// per-open-file-description; two acquires of one path in ONE process conflict): the del's
// resolve-phase GitClient.save and teardown-phase MutateDeployConfig each stalled the full
// lockTimeout against the del's own transaction hold, silently dropping their writes — the cache
// never persisted, so the next run re-stalled. Deterministic, 7/7-reproducible deploy-del hang.
//
// The dedicated file restores the genesis semantics (the pre-sdk ledger lock was a dedicated
// ~/.config/charly/installed/.lock — NEVER the config lock): the transaction lock orders
// deploy flows against EACH OTHER; brief config-file writers stay ordered by charly.yml.lock and
// legitimately interleave inside a transaction (each RMW re-reads the current file under the
// config lock and preserves the other sections).
func LedgerTxLockPath(paths *LedgerPaths) string {
	return paths.ConfigFile + ".ledger.lock"
}

// AcquireLedgerLock takes a blocking exclusive flock on the ledger TRANSACTION lock file
// (LedgerTxLockPath — NOT the config RMW lock, see its doc comment) via the shared
// AcquireFileLock primitive (filelock.go). Blocks until the lock is available.
func AcquireLedgerLock(paths *LedgerPaths) (*LedgerLock, error) {
	if err := paths.Ensure(); err != nil {
		return nil, err
	}
	release, err := AcquireFileLock(LedgerTxLockPath(paths), true)
	if err != nil {
		return nil, fmt.Errorf("ledger lock: %w", err)
	}
	return &LedgerLock{release: release}, nil
}

// Release releases the flock and closes the file.
func (l *LedgerLock) Release() error {
	if l == nil || l.release == nil {
		return nil
	}
	err := l.release()
	l.release = nil
	return err
}

// ---------------------------------------------------------------------------
// Ledger records
// ---------------------------------------------------------------------------

// SPIKE (value-type relocation, #55 cluster 4): DeployRecord/CandyRecord/
// StepRecord relocated to spec (spec/spec/ledger_records.go) — every field
// already resolved to a spec.* type and none carried methods, so they moved
// verbatim. Zero-churn aliases.
type (
	DeployRecord = spec.DeployRecord
	CandyRecord  = spec.CandyRecord
	StepRecord   = spec.StepRecord
)

// ---------------------------------------------------------------------------
// I/O — the `ledger:` section of the per-host charly.yml
// ---------------------------------------------------------------------------

// ReadLedger returns the FULL ledger maps (deploys + candies) in ONE read of the
// per-host charly.yml. The status collector uses this to avoid re-reading the
// config once per record (measured: 186 reads of a 310KB config per status run).
// STRICT: a malformed ledger is an error (never reported as an empty one).
func ReadLedger(paths *LedgerPaths) (map[string]DeployRecord, map[string]CandyRecord, error) {
	return readLedgerStrict(paths)
}

// ledgerFromRoot decodes the `ledger:` section out of a per-host config root. It is the ONE
// decoder: the best-effort reader, the strict reader and every locked writer all derive their
// maps from it, so they cannot disagree about what a `ledger:` section is.
//
// A WRONG-SHAPE section is an ERROR, never an empty ledger: `ledger:` that is not a mapping, or
// `ledger.deploys`/`ledger.candies` that are not mappings, is what the strict reader exists to
// surface (the hand-rolled decode it replaced errored on exactly these). Reading them as empty is
// how a malformed ledger becomes indistinguishable from "nothing deployed yet". A nil root (an
// absent file / empty document) is the empty ledger and NOT an error.
func ledgerFromRoot(root *yaml.Node) (map[string]DeployRecord, map[string]CandyRecord, error) {
	deploys := map[string]DeployRecord{}
	candies := map[string]CandyRecord{}
	if root == nil {
		return deploys, candies, nil
	}
	lv := perhost.Get(root, "ledger")
	if lv == nil {
		return deploys, candies, nil
	}
	if lv.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("`ledger:` is not a mapping")
	}
	if dv := perhost.Get(lv, "deploys"); dv != nil {
		if dv.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("`ledger.deploys:` is not a mapping")
		}
		if err := dv.Decode(&deploys); err != nil {
			return nil, nil, fmt.Errorf("ledger.deploys: %w", err)
		}
	}
	if cv := perhost.Get(lv, "candies"); cv != nil {
		if cv.Kind != yaml.MappingNode {
			return nil, nil, fmt.Errorf("`ledger.candies:` is not a mapping")
		}
		if err := cv.Decode(&candies); err != nil {
			return nil, nil, fmt.Errorf("ledger.candies: %w", err)
		}
	}
	return deploys, candies, nil
}

// readLedger reads the `ledger:` section of the per-host charly.yml (best-effort;
// an absent/corrupt file yields an empty ledger).
func readLedger(paths *LedgerPaths) (map[string]DeployRecord, map[string]CandyRecord) {
	doc, err := perhost.Read(paths.ConfigFile)
	if err != nil || doc == nil || len(doc.Content) == 0 {
		return map[string]DeployRecord{}, map[string]CandyRecord{}
	}
	deploys, candies, err := ledgerFromRoot(doc.Content[0])
	if err != nil {
		return map[string]DeployRecord{}, map[string]CandyRecord{}
	}
	return deploys, candies
}

// mutateLedger runs ONE locked read-modify-write of the `ledger:` section: spec/perhost is the
// per-host file's ONE writer (bounded lock, read INSIDE it, own key only, atomic rename, a corrupt
// file refused), and the maps handed to mutate are decoded from the document the lock just read —
// never a snapshot a caller loaded before the lock.
//
// This is the whole point of the shape: the previous readLedger-then-writeLedger pair read the
// ledger OUTSIDE the lock and then replaced the whole section with that stale snapshot, so two
// concurrent writes (a deploy's WriteDeployRecord and a teardown's DeleteDeployRecord, or two
// installs) each silently dropped the other's record. The mutation must therefore be COMPUTED
// INSIDE the closure, from the maps it is given.
func mutateLedger(paths *LedgerPaths, mutate func(deploys map[string]DeployRecord, candies map[string]CandyRecord) (bool, error)) error {
	return perhost.Update(paths.ConfigFile, func(root *yaml.Node) (bool, error) {
		deploys, candies, err := ledgerFromRoot(root)
		if err != nil {
			return false, fmt.Errorf("ledger %s: %w", paths.ConfigFile, err)
		}
		changed, err := mutate(deploys, candies)
		if err != nil || !changed {
			return false, err
		}
		ledgerVal := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "deploys"},
			recordMapNode(deploys),
			{Kind: yaml.ScalarNode, Value: "candies"},
			recordMapNode(candies),
		}}
		return perhost.Set(root, ledgerVal, "ledger"), nil
	})
}

// recordMapNode builds a YAML mapping node from a record map (deploy-id or
// candy-name → record), with deterministic key order.
func recordMapNode[T any](records map[string]T) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	keys := make([]string, 0, len(records))
	for k := range records {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		body, err := yaml.Marshal(records[k])
		if err != nil {
			continue
		}
		var val yaml.Node
		if yaml.Unmarshal(body, &val) != nil || len(val.Content) == 0 {
			continue
		}
		n.Content = append(n.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: k},
			val.Content[0],
		)
	}
	return n
}

// WriteDeployRecord serializes rec into the `ledger:` section under
// ledger.deploys[rec.DeployID].
func WriteDeployRecord(paths *LedgerPaths, rec *DeployRecord) error {
	if err := paths.Ensure(); err != nil {
		return err
	}
	if err := spec.ValidateRecord("deploy_record", paths.ConfigFile, rec); err != nil {
		return err
	}
	return mutateLedger(paths, func(deploys map[string]DeployRecord, _ map[string]CandyRecord) (bool, error) {
		deploys[rec.DeployID] = *rec
		return true, nil
	})
}

// ReadDeployRecord loads ledger.deploys[id]; returns nil, nil if absent.
func ReadDeployRecord(paths *LedgerPaths, id string) (*DeployRecord, error) {
	deploys, _ := readLedger(paths)
	rec, ok := deploys[id]
	if !ok {
		return nil, nil
	}
	return &rec, nil
}

// readLedgerStrict is readLedger's error-reporting twin. readLedger deliberately
// swallows a read/parse failure and yields an empty ledger, which is the right
// contract for callers that treat "no ledger yet" and "unreadable ledger" alike --
// but it is the WRONG contract for a caller that wants to tell a user their
// charly.yml is malformed. An absent file is still not an error here (nothing has
// been deployed yet); only an unreadable or unparseable one is.
func readLedgerStrict(paths *LedgerPaths) (map[string]DeployRecord, map[string]CandyRecord, error) {
	deploys := map[string]DeployRecord{}
	candies := map[string]CandyRecord{}
	// The ONE reader of the per-host document (spec/perhost), so this cannot disagree with the
	// writers about what a `ledger:` section is. perhost.Read is (nil, nil) for an absent file and
	// an error for an unreadable or unparseable one — exactly this function's strict contract.
	doc, err := perhost.Read(paths.ConfigFile)
	if err != nil {
		return nil, nil, fmt.Errorf("parse ledger %s: %w", paths.ConfigFile, err)
	}
	if doc == nil || len(doc.Content) == 0 {
		return deploys, candies, nil // never deployed on this host
	}
	deploys, candies, err = ledgerFromRoot(doc.Content[0])
	if err != nil {
		return nil, nil, fmt.Errorf("parse ledger %s: %w", paths.ConfigFile, err)
	}
	return deploys, candies, nil
}

// ListDeployIDsStrict is ListDeployIDs but reports a malformed ledger instead of
// reading it as an empty one. Prefer it wherever a user-facing command would
// otherwise print "nothing deployed" for a file it simply could not parse.
func ListDeployIDsStrict(paths *LedgerPaths) ([]string, error) {
	deploys, _, err := readLedgerStrict(paths)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(deploys))
	for id := range deploys {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// ListCandyNamesStrict is ListCandyNames with the same malformed-ledger contract
// as ListDeployIDsStrict.
func ListCandyNamesStrict(paths *LedgerPaths) ([]string, error) {
	_, candies, err := readLedgerStrict(paths)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(candies))
	for name := range candies {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// ListDeployIDs returns every deploy id in the `ledger:` section, sorted.
//
// This is the enumeration half of the ledger API. Before the relocation, a consumer
// enumerated by listing *.json stems under LedgerPaths.Deploys; that directory no longer
// exists, so without this an out-of-tree consumer cannot discover what is deployed at all —
// it can only ReadDeployRecord an id it already knows. Absent/corrupt file yields an empty
// slice, matching readLedger's best-effort contract (and the old empty-directory case).
func ListDeployIDs(paths *LedgerPaths) []string {
	deploys, _ := readLedger(paths)
	ids := make([]string, 0, len(deploys))
	for id := range deploys {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// ListCandyNames returns every candy name in the `ledger:` section, sorted.
// The candy-side counterpart of ListDeployIDs; see that doc for why it exists.
func ListCandyNames(paths *LedgerPaths) []string {
	_, candies := readLedger(paths)
	names := make([]string, 0, len(candies))
	for name := range candies {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// WriteCandyRecord serializes rec into the `ledger:` section under
// ledger.candies[rec.Candy].
func WriteCandyRecord(paths *LedgerPaths, rec *CandyRecord) error {
	if err := paths.Ensure(); err != nil {
		return err
	}
	if err := spec.ValidateRecord("candy_record", paths.ConfigFile, rec); err != nil {
		return err
	}
	return mutateLedger(paths, func(_ map[string]DeployRecord, candies map[string]CandyRecord) (bool, error) {
		candies[rec.Candy] = *rec
		return true, nil
	})
}

// ReadCandyRecord loads ledger.candies[layer]; returns nil, nil if absent.
func ReadCandyRecord(paths *LedgerPaths, layer string) (*CandyRecord, error) {
	_, candies := readLedger(paths)
	rec, ok := candies[layer]
	if !ok {
		return nil, nil
	}
	return &rec, nil
}

// DeleteDeployRecord removes ledger.deploys[id]; silently ignores not-found
// (teardown is idempotent).
func DeleteDeployRecord(paths *LedgerPaths, id string) error {
	return mutateLedger(paths, func(deploys map[string]DeployRecord, _ map[string]CandyRecord) (bool, error) {
		if _, ok := deploys[id]; !ok {
			return false, nil
		}
		delete(deploys, id)
		return true, nil
	})
}

// DeleteCandyRecord removes ledger.candies[layer].
func DeleteCandyRecord(paths *LedgerPaths, layer string) error {
	return mutateLedger(paths, func(_ map[string]DeployRecord, candies map[string]CandyRecord) (bool, error) {
		if _, ok := candies[layer]; !ok {
			return false, nil
		}
		delete(candies, layer)
		return true, nil
	})
}

// ---------------------------------------------------------------------------
// Refcount helpers
// ---------------------------------------------------------------------------

// AddCandyDeployment adds deployID to candy.DeployedBy and writes the record.
// Used at install time.
//
// A candy record is SHARED by every deploy that uses it (refcounted by DeployedBy),
// so its reverse_ops must be the UNION of the ops each deploy contributed — a
// replacement would lose an earlier deploy's teardown and leak its resource. The
// callback's `rec.ReverseOps = …` is therefore treated as DECLARING THIS deploy's ops
// and merged (content-dedup) over the ops already recorded, rather than replacing
// them; see MergeReverseOps and charly#687.
func AddCandyDeployment(paths *LedgerPaths, candyName, deployID string, update func(*CandyRecord)) error {
	return mutateLedger(paths, func(_ map[string]DeployRecord, candies map[string]CandyRecord) (bool, error) {
		rec, ok := candies[candyName]
		if !ok {
			rec = CandyRecord{
				Candy:      candyName,
				DeployedAt: time.Now().UTC().Format(time.RFC3339),
			}
		}
		if !containsString(rec.DeployedBy, deployID) {
			rec.DeployedBy = append(rec.DeployedBy, deployID)
		}
		priorOps := append([]spec.ReverseOp(nil), rec.ReverseOps...)
		if update != nil {
			update(&rec)
		}
		rec.ReverseOps = MergeReverseOps(priorOps, rec.ReverseOps)
		if err := spec.ValidateRecord("candy_record", paths.ConfigFile, &rec); err != nil {
			return false, err
		}
		candies[candyName] = rec
		return true, nil
	})
}

// RemoveCandyDeployment decrements a candy's deployed_by set. Returns
// (recordAfter, shouldFullyRemove, error). When shouldFullyRemove is true, the
// caller should perform the actual file/package/service teardown and then delete
// the candy ledger entry.
func RemoveCandyDeployment(paths *LedgerPaths, candyName, deployID string) (*CandyRecord, bool, error) {
	var (
		out         *CandyRecord
		fullyRemove bool
	)
	err := mutateLedger(paths, func(_ map[string]DeployRecord, candies map[string]CandyRecord) (bool, error) {
		rec, ok := candies[candyName]
		if !ok {
			return false, nil // already gone
		}
		kept := rec.DeployedBy[:0]
		for _, id := range rec.DeployedBy {
			if id != deployID {
				kept = append(kept, id)
			}
		}
		rec.DeployedBy = kept
		out = &rec
		if len(rec.DeployedBy) == 0 {
			// The caller performs the teardown and then deletes the entry: the record stays on
			// disk untouched until it does, exactly as before.
			fullyRemove = true
			return false, nil
		}
		candies[candyName] = rec
		return true, nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, fullyRemove, nil
}

func containsString(s []string, v string) bool {
	return slices.Contains(s, v)
}

// MergeReverseOps returns existing plus every op in incoming not already present.
// Dedup is by CONTENT (reflect.DeepEqual: ReverseOp carries an Extra map, so `==`
// cannot compare it). A shared candy record's reverse_ops are the UNION of every
// deploy's ops, because teardown replays the whole list only when the refcount
// empties — so an overwrite silently drops an earlier deploy's teardown.
//
// charly#687: two `deploy:kindcluster` deploys (a root + its member) each record
// `kind delete cluster --name <that deploy's cluster>` against the SHARED
// `plugin-kube` provider candy. The second write overwrote the first, so teardown
// deleted only the member's cluster and left the root's running. Merging keeps both,
// and dedup makes a re-run (same deploy, same op) idempotent.
func MergeReverseOps(existing, incoming []spec.ReverseOp) []spec.ReverseOp {
	if len(incoming) == 0 {
		return existing
	}
	out := append([]spec.ReverseOp(nil), existing...)
	for _, op := range incoming {
		if !containsReverseOp(out, op) {
			out = append(out, op)
		}
	}
	return out
}

func containsReverseOp(ops []spec.ReverseOp, want spec.ReverseOp) bool {
	for _, op := range ops {
		if reflect.DeepEqual(op, want) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Executor-routed ledger I/O for nested deploys.
//
// A nested host-deploy (e.g. arch-vm.arch-host — host-target running INSIDE a VM
// via SSH) must write its ledger on the SUBSTRATE filesystem (guest HOME), not
// on the operator's local FS. The ancestor-executor-chain derivation in
// deploy_add_cmd.go already routes install commands through the correct
// executor; the ledger needs the same treatment.
// ---------------------------------------------------------------------------

// AddCandyDeploymentVia is the executor-routed variant of AddCandyDeployment.
// When exec is nil or a local executor, it falls back to operator-side file I/O
// (today's behaviour). When exec is a non-local DeployExecutor (SSHExecutor /
// NestedExecutor), the ledger I/O goes through exec.GetFile + exec.RunUser so
// the ledger lands on the substrate's filesystem under the substrate's
// ~/.config/charly/charly.yml — matching the install's actual venue
// (arch-vm.arch-host writes in the arch VM guest; sway-pod with nested pods
// writes in the parent pod; etc.).
func AddCandyDeploymentVia(exec spec.DeployExecutor, paths *LedgerPaths, candyName, deployID string, update func(*CandyRecord)) error {
	if exec == nil {
		return AddCandyDeployment(paths, candyName, deployID, update)
	}
	if _, isLocal := exec.(ShellExecutor); isLocal {
		return AddCandyDeployment(paths, candyName, deployID, update)
	}
	ctx := context.Background()
	// Substrate ledger: the `ledger:` section of the substrate's per-host
	// charly.yml. `~` resolves in the substrate shell.
	const remoteFile = "~/.config/charly/charly.yml"
	data, err := exec.GetFile(ctx, remoteFile, false, EmitOpts{})
	// A substrate with no ledger yet is not a failure: the file is legitimately
	// absent on a fresh guest, and mutateRemoteLedger builds a fresh document
	// from the empty bytes while the `mkdir -p` write below creates the file.
	// Only a REAL read failure (permission denied, broken channel) is fatal.
	if err != nil && !IsNotFound(err) {
		return err
	}
	// Read-modify-write the substrate's charly.yml: preserve every other key
	// (deploy:, provides:, cache:, system:), update only the ledger: section.
	out, err := mutateRemoteLedger(data, func(deploys map[string]DeployRecord, candies map[string]CandyRecord) (map[string]DeployRecord, map[string]CandyRecord, error) {
		rec, ok := candies[candyName]
		if !ok {
			rec = CandyRecord{
				Candy:      candyName,
				DeployedAt: time.Now().UTC().Format(time.RFC3339),
			}
		}
		if !containsString(rec.DeployedBy, deployID) {
			rec.DeployedBy = append(rec.DeployedBy, deployID)
		}
		priorOps := append([]spec.ReverseOp(nil), rec.ReverseOps...)
		if update != nil {
			update(&rec)
		}
		rec.ReverseOps = MergeReverseOps(priorOps, rec.ReverseOps)
		if err := spec.ValidateRecord("candy_record", remoteFile, &rec); err != nil {
			return nil, nil, err
		}
		candies[candyName] = rec
		return deploys, candies, nil
	})
	if err != nil {
		return err
	}
	script := "mkdir -p ~/.config/charly && cat > " + remoteFile + " <<'CHARLY_LEDGER_EOF'\n" +
		string(out) + "\nCHARLY_LEDGER_EOF\n"
	if runErr := exec.RunUser(ctx, script, EmitOpts{}); runErr != nil {
		return fmt.Errorf("AddCandyDeploymentVia: write via executor: %w", runErr)
	}
	return nil
}

// WriteDeployRecordVia is the executor-routed variant of WriteDeployRecord. Same
// semantics as AddCandyDeploymentVia but for deploy records.
func WriteDeployRecordVia(exec spec.DeployExecutor, paths *LedgerPaths, rec *DeployRecord) error {
	if exec == nil {
		return WriteDeployRecord(paths, rec)
	}
	if _, isLocal := exec.(ShellExecutor); isLocal {
		return WriteDeployRecord(paths, rec)
	}
	ctx := context.Background()
	const remoteFile = "~/.config/charly/charly.yml"
	if err := spec.ValidateRecord("deploy_record", remoteFile, rec); err != nil {
		return err
	}
	data, err := exec.GetFile(ctx, remoteFile, false, EmitOpts{})
	// Same tolerance as AddCandyDeploymentVia: an absent substrate ledger is the
	// normal state of a fresh guest, not a read failure.
	if err != nil && !IsNotFound(err) {
		return err
	}
	out, err := mutateRemoteLedger(data, func(deploys map[string]DeployRecord, candies map[string]CandyRecord) (map[string]DeployRecord, map[string]CandyRecord, error) {
		deploys[rec.DeployID] = *rec
		return deploys, candies, nil
	})
	if err != nil {
		return err
	}
	script := "mkdir -p ~/.config/charly && cat > " + remoteFile + " <<'CHARLY_LEDGER_EOF'\n" +
		string(out) + "\nCHARLY_LEDGER_EOF\n"
	return exec.RunUser(ctx, script, EmitOpts{})
}

// mutateRemoteLedger reads the substrate's charly.yml bytes (may be empty/absent),
// applies the ledger mutation, and returns the updated file bytes with every other
// key preserved.
func mutateRemoteLedger(data []byte, mutate func(map[string]DeployRecord, map[string]CandyRecord) (map[string]DeployRecord, map[string]CandyRecord, error)) ([]byte, error) {
	var doc yaml.Node
	if len(data) > 0 {
		if yaml.Unmarshal(data, &doc) != nil {
			return nil, fmt.Errorf("ledger: refusing to clobber a corrupt substrate charly.yml")
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{
			{Kind: yaml.MappingNode, Tag: "!!map"},
		}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("ledger: substrate charly.yml is not a mapping")
	}
	// Decode the current ledger section (if any).
	deploys := map[string]DeployRecord{}
	candies := map[string]CandyRecord{}
	if lv := FindMappingValue(root, "ledger"); lv != nil && lv.Kind == yaml.MappingNode {
		if dv := FindMappingValue(lv, "deploys"); dv != nil {
			_ = dv.Decode(&deploys)
		}
		if cv := FindMappingValue(lv, "candies"); cv != nil {
			_ = cv.Decode(&candies)
		}
	}
	deploys, candies, err := mutate(deploys, candies)
	if err != nil {
		return nil, err
	}
	ledgerVal := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "deploys"},
		recordMapNode(deploys),
		{Kind: yaml.ScalarNode, Value: "candies"},
		recordMapNode(candies),
	}}
	SetMappingKey(root, "ledger", ledgerVal)
	return yaml.Marshal(&doc)
}
