package fleetproof

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	dirMode      = 0o700
	fileMode     = 0o400
	receiptDir   = "fleet-receipts"
	latestName   = "latest"
	liveOrigin   = "controller-live-v1"
	liveProof    = v1.ProofProvenance_PROOF_PROVENANCE_LIVE
	maxReference = 512
	maxObject    = 64 << 20
	// ReceiptPageBytes bounds one authorized response before base64 encoding.
	ReceiptPageBytes = 4096
)

var (
	errStorage   = errors.New("unsafe or inaccessible fleet receipt storage")
	errChanged   = errors.New("fleet receipt publication changed")
	errDamaged   = errors.New("broken fleet receipt publication")
	errSource    = errors.New("not a controller live fleet receipt")
	errDuplicate = errors.New("fleet exercise or receipt already sealed")
)

// ReceiptWriter belongs only behind authenticated control. StateDir is the
// absolute parent of the controller store; AliasKey is private installation
// material, never part of a receipt or required by ReceiptReader.
type ReceiptWriter struct {
	StateDir string
	AliasKey [sha256.Size]byte
}

// ReceiptReader opens existing files only. It deliberately has no Seal method.
type ReceiptReader struct {
	StateDir string
}

type publication struct {
	sequence int
	exercise string
	id       string
	digest   string
}

func (pub publication) reference() []byte {
	return fmt.Appendf(nil, "%s %d %s %s %s\n", liveOrigin, pub.sequence, pub.exercise, pub.id, pub.digest)
}

func parseReference(data []byte) (publication, error) {
	const fields = 5
	parts := strings.Fields(string(data))
	if len(parts) != fields || parts[0] != liveOrigin {
		return publication{}, errDamaged
	}
	sequence, err := strconv.Atoi(parts[1])
	if err != nil || sequence < 1 || !ValidReceiptID(parts[2]) || !ValidReceiptID(parts[3]) || !digestText(parts[4]) {
		return publication{}, errDamaged
	}
	pub := publication{sequence, parts[2], parts[3], parts[4]}
	if !bytes.Equal(pub.reference(), data) {
		return publication{}, errDamaged
	}
	return pub, nil
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (pub publication) receipt(data []byte) Receipt {
	return Receipt{Ref: &v1.FleetReceiptRef{Version: Version, ReceiptId: pub.id, Sha256: pub.digest}, Bytes: data}
}

func checkSource(exercise *v1.FleetExercise) error {
	if exercise.GetProvenance() != liveProof {
		return errSource
	}
	for _, observation := range exercise.Observations {
		if observation.GetProvenance() != liveProof {
			return errSource
		}
	}
	if exercise.Version != Version || !ValidReceiptID(exercise.ExerciseId) || !ValidReceiptID(exercise.ReceiptId) ||
		exercise.GetScenario().GetVersion() != Version || !ValidReceiptID(exercise.Scenario.ScenarioId) {
		return errProjection
	}
	return nil
}

// Seal freezes a copy before opening storage. An interrupted publication leaves
// evidence of the interruption, not permission to return yesterday's result.
func (writer ReceiptWriter) Seal(ctx context.Context, input *v1.FleetExercise) (Receipt, error) {
	exercise := proto.CloneOf(input)
	if err := checkSource(exercise); err != nil {
		return Receipt{}, err
	}
	if err := writer.project(exercise); err != nil {
		return Receipt{}, err
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(exercise)
	if err != nil || len(data) > maxObject {
		return Receipt{}, errProjection
	}
	dir, err := openReceipts(ctx, writer.StateDir, true)
	if err != nil {
		return Receipt{}, err
	}
	defer dir.Close()
	pub := publication{id: exercise.ReceiptId, exercise: exercise.ExerciseId, digest: checksum(data)}
	current, err := catalog(dir, pub)
	if err != nil {
		return Receipt{}, err
	}
	pub.sequence = current.sequence + 1
	if writeErr := publish(dir, pub.id+".pb", data); writeErr != nil {
		return Receipt{}, writeErr
	}
	ref := pub.reference()
	if sealErr := publish(dir, pub.id+".ref", ref); sealErr != nil {
		return Receipt{}, sealErr
	}
	if advanceErr := publish(dir, latestName, ref); advanceErr != nil {
		return Receipt{}, advanceErr
	}
	return pub.receipt(data), nil
}

// All names except latest are linked without replacement. A directory sync
// after each step orders the durable bytes, permanent seal and latest pointer.
func publish(dir *os.File, name string, data []byte) error {
	const stage = ".publishing"
	file, err := openAt(dir, stage, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY)
	if err != nil {
		return errStorage
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	if closeErr := file.Close(); writeErr != nil || syncErr != nil || closeErr != nil {
		return errStorage
	}
	fd := int(dir.Fd())
	if name == latestName {
		err = unix.Renameat(fd, stage, fd, name)
	} else if err = unix.Linkat(fd, stage, fd, name, 0); err == nil {
		err = unix.Unlinkat(fd, stage, 0)
	}
	if err != nil || dir.Sync() != nil {
		return errStorage
	}
	return nil
}

// Latest requires exactly the final publication, even when the directory
// contains older intact objects. A missing pointer in an existing store fails.
func (reader ReceiptReader) Latest(ctx context.Context) (Receipt, error) {
	return reader.read(ctx, "")
}

// ByID uses only the immutable per-ID seal, never the moving pointer.
func (reader ReceiptReader) ByID(ctx context.Context, id string) (Receipt, error) {
	if !ValidReceiptID(id) {
		return Receipt{}, errProjection
	}
	return reader.read(ctx, id)
}

func (reader ReceiptReader) read(ctx context.Context, id string) (Receipt, error) {
	dir, err := openReceipts(ctx, reader.StateDir, false)
	if err != nil {
		return Receipt{}, err
	}
	defer dir.Close()
	before, err := dir.Stat()
	if err != nil {
		return Receipt{}, errStorage
	}
	var pub publication
	if id == "" {
		pub, err = catalog(dir, publication{})
	} else {
		pub, err = lookup(dir, id)
	}
	if err != nil {
		return Receipt{}, err
	}
	data, err := readPrivate(dir, pub.id+".pb", maxObject)
	if err != nil || checksum(data) != pub.digest {
		return Receipt{}, errDamaged
	}
	if validationErr := validateObject(data, pub); validationErr != nil {
		return Receipt{}, validationErr
	}
	after, err := dir.Stat()
	if err != nil || !unchanged(before, after) {
		return Receipt{}, errChanged
	}
	return pub.receipt(data), nil
}

func validateObject(data []byte, pub publication) error {
	var exercise v1.FleetExercise
	if proto.Unmarshal(data, &exercise) != nil || exercise.ExerciseId != pub.exercise || exercise.ReceiptId != pub.id {
		return errDamaged
	}
	if err := checkSource(&exercise); err != nil {
		return err
	}
	if err := walkProjection(exercise.ProtoReflect(), nil); err != nil {
		return err
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(&exercise)
	if err != nil || !bytes.Equal(data, encoded) {
		return errDamaged
	}
	return nil
}

func lookup(dir *os.File, id string) (publication, error) {
	data, err := readPrivate(dir, id+".ref", maxReference)
	if errors.Is(err, fs.ErrNotExist) {
		var stat unix.Stat_t
		if errors.Is(unix.Fstatat(int(dir.Fd()), id+".pb", &stat, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) {
			return publication{}, ErrAbsent
		}
	}
	if err != nil {
		return publication{}, errDamaged
	}
	pub, err := parseReference(data)
	if err != nil || pub.id != id {
		return publication{}, errDamaged
	}
	return pub, nil
}

// The protected seals also form a dense publication sequence. A rolled-back
// pointer, dangling seal or leftover staging file is not an empty store.
func catalog(dir *os.File, candidate publication) (publication, error) {
	// Start a fresh enumeration after acquiring the publication lock.
	listing, err := openAt(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return publication{}, errStorage
	}
	defer listing.Close()
	names, err := listing.Readdirnames(-1)
	if err != nil {
		return publication{}, errStorage
	}
	if len(names) == 0 && candidate.id != "" {
		return publication{}, nil
	}
	data, err := readPrivate(dir, latestName, maxReference)
	if err != nil {
		return publication{}, errDamaged
	}
	latest, err := parseReference(data)
	const filesPerObject = 2
	if err != nil || latest.sequence != (len(names)-1)/filesPerObject || (len(names)-1)%filesPerObject != 0 {
		return publication{}, errDamaged
	}
	if catalogErr := checkCatalog(dir, names, latest, candidate); catalogErr != nil {
		return publication{}, catalogErr
	}
	return latest, nil
}

func checkCatalog(dir *os.File, names []string, latest, candidate publication) error {
	seen := make(map[int]bool)
	exercises := make(map[string]bool)
	for _, name := range names {
		id, ok := strings.CutSuffix(name, ".ref")
		if !ok {
			continue
		}
		if !ValidReceiptID(id) {
			return errDamaged
		}
		pub, err := lookup(dir, id)
		if err != nil || seen[pub.sequence] || exercises[pub.exercise] || pub.sequence > latest.sequence {
			return errDamaged
		}
		if pub.sequence == latest.sequence && pub != latest {
			return errDamaged
		}
		if id == candidate.id || pub.exercise == candidate.exercise {
			return errDuplicate
		}
		if !regularAt(dir, id+".pb") {
			return errDamaged
		}
		seen[pub.sequence], exercises[pub.exercise] = true, true
	}
	if len(seen) != latest.sequence {
		return errDamaged
	}
	return nil
}

func regularAt(dir *os.File, name string) bool {
	var stat unix.Stat_t
	return unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Nlink == 1 && int(stat.Uid) == os.Geteuid() && stat.Mode&0o777 == fileMode
}

func unchanged(before, after fs.FileInfo) bool {
	return os.SameFile(before, after) && before.Mode() == after.Mode() && before.Size() == after.Size() &&
		before.ModTime().Equal(after.ModTime())
}

func readPrivate(dir *os.File, name string, limit int64) ([]byte, error) {
	file, err := openAt(dir, name, unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil || !before.Mode().IsRegular() || !owned(before, fileMode) || before.Size() > limit {
		return nil, errStorage
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) != before.Size() {
		return nil, errStorage
	}
	after, err := file.Stat()
	if err != nil || !unchanged(before, after) || !owned(after, fileMode) || !regularAt(dir, name) {
		return nil, errChanged
	}
	return data, nil
}

func owned(info fs.FileInfo, mode fs.FileMode) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm() == mode && (info.IsDir() || stat.Nlink == 1)
}

func openAt(parent *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, fileMode)
	if errors.Is(err, unix.ENOENT) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, errStorage
	}
	return os.NewFile(uintptr(fd), name), nil
}

func openReceipts(ctx context.Context, stateDir string, writing bool) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("open fleet receipts: %w", err)
	}
	state, err := openState(stateDir)
	if writing && errors.Is(err, ErrAbsent) {
		return nil, errStorage
	}
	if err != nil {
		return nil, err
	}
	defer state.Close()
	lock := unix.LOCK_SH | unix.LOCK_NB
	if writing {
		lock = unix.LOCK_EX
		err = unix.Mkdirat(int(state.Fd()), receiptDir, dirMode)
		if err != nil && !errors.Is(err, unix.EEXIST) || state.Sync() != nil {
			return nil, errStorage
		}
	}
	dir, err := openAt(state, receiptDir, unix.O_RDONLY|unix.O_DIRECTORY)
	if errors.Is(err, fs.ErrNotExist) && !writing {
		return nil, ErrAbsent
	}
	if err != nil {
		return nil, errStorage
	}
	info, err := dir.Stat()
	if err != nil || !owned(info, dirMode) {
		defer dir.Close()
		return nil, errStorage
	}
	if unix.Flock(int(dir.Fd()), lock) != nil {
		defer dir.Close()
		return nil, errChanged
	}
	return dir, nil
}

// Traverse from root by descriptor. Do not follow even an ancestor symlink,
// accept a project checkout, or trust a directory another user can replace.
func openState(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errStorage
	}
	dir, err := os.Open("/")
	if err != nil {
		return nil, errStorage
	}
	for _, part := range strings.Split(path[1:], "/") {
		parent := dir
		dir, err = openChild(parent, part)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrAbsent
		}
		if err != nil {
			return nil, errStorage
		}
	}
	info, err := dir.Stat()
	if err != nil || !owned(info, dirMode) {
		defer dir.Close()
		return nil, errStorage
	}
	return dir, nil
}

func openChild(parent *os.File, part string) (*os.File, error) {
	defer parent.Close()
	dir, err := openAt(parent, part, unix.O_DIRECTORY|unix.O_RDONLY)
	if err != nil {
		return nil, err
	}
	if !trustedDirectory(dir) {
		defer dir.Close()
		return nil, errStorage
	}
	return dir, nil
}

func trustedDirectory(dir *os.File) bool {
	info, err := dir.Stat()
	if err != nil {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != 0 && int(stat.Uid) != os.Geteuid() ||
		info.Mode()&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
		return false
	}
	var marker unix.Stat_t
	return errors.Is(unix.Fstatat(int(dir.Fd()), ".git", &marker, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT)
}

// Current reads only the projected release manifest maintained by installation,
// never the receipt's view of what was deployed. Missing pins are not absence.
func (reader ReceiptReader) Current(ctx context.Context, ref *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	if ctx.Err() != nil || ref.GetVersion() != Version || !ValidReceiptID(ref.ScenarioId) {
		return nil, errStorage
	}
	dir, err := openState(reader.StateDir)
	if err != nil {
		return nil, errStorage
	}
	defer dir.Close()
	data, err := readPrivate(dir, "deployed-"+ref.ScenarioId+".pb", maxObject)
	tuple := new(v1.ProofTuple)
	if err != nil || proto.Unmarshal(data, tuple) != nil || walkProjection(tuple.ProtoReflect(), nil) != nil {
		return nil, errStorage
	}
	return tuple, nil
}

// OpenIntents binds the runner's claims to the same checked controller state
// as its publications. Verify identity across the path-based Root open.
func (writer ReceiptWriter) OpenIntents() (*os.Root, error) {
	state, err := openState(writer.StateDir)
	if err != nil {
		return nil, errStorage
	}
	defer state.Close()
	expected, err := state.Stat()
	if err != nil {
		return nil, errStorage
	}
	root, err := os.OpenRoot(writer.StateDir)
	if err != nil {
		return nil, errStorage
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, actual) {
		return nil, errors.Join(errChanged, root.Close())
	}
	return root, nil
}
