package fleettransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const (
	privateMode    = 0o600
	sealName       = "receipt"
	ownerName      = "owner"
	stdoutName     = "stdout"
	stderrName     = "stderr"
	diagnosticName = "diagnostic"
)

// All private entries have locally derived, single-component names. No
// overwrite, truncation, link traversal or in-place modification of a seal.
func (d outputDir) create(name string, data []byte) error {
	flags := unix.O_WRONLY | unix.O_CLOEXEC | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW
	fd, err := unix.Openat(d.fd(), name, flags, privateMode)
	if err != nil {
		return errReturn
	}
	if err = writePrivate(fd, data); err != nil || d.Sync() != nil {
		return errReturn
	}
	return nil
}

func writePrivate(fd int, data []byte) error {
	file := os.NewFile(uintptr(fd), "private")
	_, err := file.Write(data)
	syncErr := file.Sync()
	if file.Close() != nil || err != nil || syncErr != nil {
		return errReturn
	}
	return nil
}

func (s *returnSet) appendStream(channel *guardedChannel, data []byte) error {
	name := channel.name
	before, err := s.dir.stat(name)
	if err != nil || !unchanged(before, channel.stamp) {
		return errReturn
	}
	flags := unix.O_WRONLY | unix.O_CLOEXEC | unix.O_APPEND | unix.O_NONBLOCK | unix.O_NOFOLLOW
	fd, err := unix.Openat(s.dir.fd(), name, flags, 0)
	if err != nil {
		return errReturn
	}
	var opened unix.Stat_t
	if unix.Fstat(fd, &opened) != nil || !unchanged(before, opened) {
		defer os.NewFile(uintptr(fd), name).Close()
		return errReturn
	}
	if writePrivate(fd, data) != nil {
		return errReturn
	}
	after, err := s.dir.stat(name)
	if err != nil || after.Ino != before.Ino || after.Dev != before.Dev || after.Nlink != 1 ||
		after.Size != before.Size+int64(len(data)) {
		return errReturn
	}
	channel.stamp = after
	return nil
}

func setDirectory(root string, fence *wire.Fence, create bool) (outputDir, error) {
	id, err := messageDigest(fence)
	if err != nil || !completeFence(fence) {
		return outputDir{}, errReturn
	}
	parent, err := outputRoot(root, create)
	if err != nil {
		return outputDir{}, err
	}
	defer parent.Close()
	if !parent.private() {
		return outputDir{}, errReturn
	}
	dir, err := directoryAt(parent.fd(), id, create)
	if err != nil {
		return outputDir{}, err
	}
	if !dir.private() || unix.Flock(dir.fd(), unix.LOCK_EX|unix.LOCK_NB) != nil || !dir.owned(id, create) {
		defer dir.Close()
		return outputDir{}, errReturn
	}
	return dir, nil
}

func (d outputDir) owned(id string, create bool) bool {
	marker, err := d.read(ownerName, int64(len(id)))
	if !create || !errors.Is(err, fs.ErrNotExist) {
		return err == nil && string(marker) == id
	}
	names, err := d.Readdirnames(-1)
	if err != nil || len(names) != 0 {
		return false
	}
	for _, name := range []string{stdoutName, stderrName, diagnosticName} {
		if d.create(name, nil) != nil {
			return false
		}
	}
	return d.create(ownerName, []byte(id)) == nil
}

func openReturn(ctx context.Context, root string, plan Plan, policy Policy) (*returnSet, error) {
	rules, err := outputRules(plan, policy)
	if err != nil || ctx.Err() != nil {
		return nil, errReturn
	}
	dir, err := setDirectory(root, rules.Fence, true)
	if err != nil {
		return nil, err
	}
	set := &returnSet{returnRules: rules, dir: dir, channels: []*guardedChannel{
		{channel: wire.Channel_CHANNEL_STDOUT, name: stdoutName},
		{channel: wire.Channel_CHANNEL_STDERR, name: stderrName},
		{channel: wire.Channel_CHANNEL_DIAGNOSTIC, name: diagnosticName},
	}}
	if err = set.resume(); err != nil {
		defer dir.Close()
		return nil, err
	}
	return set, nil
}

func (s *returnSet) resume() error {
	for _, channel := range s.channels {
		info, err := s.dir.stat(channel.name)
		if err != nil || info.Nlink != 1 || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Size < 0 {
			return errReturn
		}
		channel.size, channel.stamp = info.Size, info
		if _, err = channel.scan(s, nil); err != nil {
			return err
		}
	}
	data, err := s.dir.read(sealName, MaxFrameBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	frame := new(wire.Frame)
	if err != nil || proto.Unmarshal(data, frame) != nil || checkFrame(frame) != nil ||
		!proto.Equal(frame.Fence, s.Fence) {
		return errReturn
	}
	return s.seal(frame.GetReceipt())
}

func (s *returnSet) stageFiles(files map[string][]byte, receipt *wire.Receipt) error {
	remaining := s.Manifest.Outputs.GetMaxBytes()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		item, data := s.paths[name], files[name]
		if item.Delivery != returnFiles {
			remaining -= int64(len(data))
			continue
		}
		if s.containsLocal(files, data) {
			return errReturn
		}
		if item.Dump {
			data = []byte(s.clean(string(data)))
		}
		if int64(len(data)) > remaining || s.clean(string(data)) != string(data) {
			return errReturn
		}
		remaining -= int64(len(data))
		id, err := evidenceID(s.Fence, name)
		if err != nil {
			return err
		}
		ref := &fleetv1.FleetEvidence{ArtifactId: id, Sha256: outputSHA(data), SizeBytes: int64(len(data))}
		if storeBlobErr := s.storeBlob(ref, data); storeBlobErr != nil {
			return storeBlobErr
		}
		receipt.Artifacts = append(receipt.Artifacts, &wire.Artifact{Output: item, Evidence: ref})
	}
	if remaining < 0 {
		return errReturn
	}
	return nil
}

func (s *returnSet) containsLocal(files map[string][]byte, data []byte) bool {
	for name, local := range files {
		if s.paths[name].Delivery == localFiles && len(local) != 0 && bytes.Contains(data, local) {
			return true
		}
	}
	return false
}

func (s *returnSet) storeBlob(ref *fleetv1.FleetEvidence, data []byte) error {
	if outputSHA(data) != ref.Sha256 || int64(len(data)) != ref.SizeBytes || s.clean(string(data)) != string(data) {
		return errReturn
	}
	name := blobPrefix + ref.Sha256
	prior, err := s.dir.read(name, ref.SizeBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return s.dir.create(name, data)
	}
	if err != nil || !bytes.Equal(prior, data) {
		return errReturn
	}
	return nil
}

func findBlob(receipt *wire.Receipt, digest string) *fleetv1.FleetEvidence {
	for _, artifact := range receipt.GetArtifacts() {
		if artifact.Evidence.Sha256 == digest {
			return artifact.Evidence
		}
	}
	return nil
}

func (s *returnSet) verified(ref *fleetv1.FleetEvidence, receipt *wire.Receipt) ([]byte, error) {
	data, err := s.dir.read(blobPrefix+ref.Sha256, ref.SizeBytes)
	if err != nil || int64(len(data)) != ref.SizeBytes || outputSHA(data) != ref.Sha256 ||
		s.clean(string(data)) != string(data) {
		return nil, errReturn
	}
	if !classifiedBlob(receipt, ref.Sha256, data) {
		return nil, errReturn
	}
	return data, nil
}

// One digest may serve several declared paths. Check every use, not just
// the first reference supplying the download size.
func classifiedBlob(receipt *wire.Receipt, digest string, data []byte) bool {
	if !dumpContent(data) {
		return true
	}
	for _, artifact := range receipt.Artifacts {
		if artifact.Evidence.Sha256 == digest && !artifact.Output.Dump {
			return false
		}
	}
	return true
}

func (s *returnSet) seal(receipt *wire.Receipt) error {
	if s.validate(receipt) != nil || s.verifyStreams(receipt) != nil {
		return errReturn
	}
	for _, artifact := range receipt.Artifacts {
		if _, err := s.verified(artifact.Evidence, receipt); err != nil {
			return err
		}
	}
	frame := &wire.Frame{Version: ProtocolVersion, Fence: s.Fence, Operation: &wire.Frame_Receipt{Receipt: receipt}}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(frame)
	if err != nil {
		return errReturn
	}
	prior, err := s.dir.read(sealName, MaxFrameBytes)
	if errors.Is(err, fs.ErrNotExist) {
		err = s.dir.create(sealName, data)
	} else if !bytes.Equal(prior, data) {
		return errReturn
	}
	if err != nil {
		return errReturn
	}
	s.receipt, s.digest = proto.CloneOf(receipt), outputSHA(data)
	return nil
}

type privateResults struct{ root string }

// NewResultStore binds all staged and committed reads to a controller-owned directory.
func NewResultStore(privateRoot string) ResultStore { return privateResults{privateRoot} }

type receiving struct {
	*returnSet
	observer Observer
	durable  atomic.Pointer[wire.Cursor]
	accepted *wire.Receipt
	partial  map[string][]byte
	complete map[string]bool
	// activity is the shared activity lock held for this collection's life.
	activity *os.File
	release  sync.Once
}

// Close ends the collection and then releases the shared activity lock.
func (i *receiving) Close() error {
	err := i.returnSet.Close()
	i.release.Do(func() {
		if i.activity != nil {
			err = errors.Join(err, i.activity.Close())
		}
	})
	return err
}

func (p privateResults) Begin(ctx context.Context, plan Plan, policy Policy, out Observer) (Import, error) {
	// The root must exist before the activity lock can be taken. Creating it
	// here is exactly the creation openReturn would perform.
	root, err := outputRoot(p.root, true)
	if err != nil {
		return nil, err
	}
	if err := root.Close(); err != nil {
		return nil, errReturn
	}
	// The shared lock lasts for the whole collection. An exclusion cannot be
	// decided while it runs, and it refuses while an exclusion holds the root.
	lock, err := lockActivity(p.root, false)
	if err != nil {
		return nil, err
	}
	if held, err := activityExclusionHeld(p.root); err != nil || held {
		return nil, errors.Join(ErrActivityRefused, err, lock.Close())
	}
	set, err := openReturn(ctx, p.root, plan, policy)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	in := &receiving{returnSet: set, observer: out, accepted: set.receipt,
		partial: make(map[string][]byte), complete: make(map[string]bool), activity: lock}
	in.durable.Store(set.cursor())
	return in, nil
}

func (i *receiving) Cursor() *wire.Cursor {
	// The observer can checkpoint an offset from inside Progress.
	return proto.CloneOf(i.durable.Load())
}

func (i *receiving) Pulse(ctx context.Context, fence *wire.Fence, sample *fleetv1.FleetReadings) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.failed || ctx.Err() != nil || !proto.Equal(i.Fence, fence) || !i.readings(sample) {
		return errReturn
	}
	if i.observer != nil && i.observer.Pulse(ctx, proto.CloneOf(fence), proto.CloneOf(sample)) != nil {
		return errReturn
	}
	return nil
}

func (i *receiving) Progress(ctx context.Context, fence *wire.Fence, packet *wire.Progress) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.failed || i.accepted != nil || ctx.Err() != nil || !proto.Equal(i.Fence, fence) ||
		len(packet.GetRedacted()) == 0 || !knownMessage(packet.ProtoReflect()) || proto.Size(packet) > MaxFrameBytes {
		return errReturn
	}
	for _, channel := range i.channels {
		if channel.channel == packet.Channel && packet.Offset >= channel.size &&
			packet.Offset-channel.size == int64(len(channel.pending)) {
			return i.receive(ctx, channel, packet.Redacted, false)
		}
	}
	return errReturn
}

func (i *receiving) receive(ctx context.Context, channel *guardedChannel, data []byte, final bool) error {
	offset := channel.size
	verified, err := channel.consume(i.returnSet, data, final, true)
	if err != nil {
		i.failed = true
		return err
	}
	i.durable.Store(i.cursor())
	return sendProgress(ctx, i.observer, i.Fence, channel.channel, offset, verified)
}

func (i *receiving) Accept(ctx context.Context, receipt *wire.Receipt) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.failed || ctx.Err() != nil || i.validate(receipt) != nil {
		return errReturn
	}
	if i.accepted != nil && !proto.Equal(i.accepted, receipt) {
		return errReturn
	}
	// Do not make an unterminated trailing line durable or visible until
	// the complete stream, including that tail, matches the receipt.
	if i.verifyStreams(receipt) != nil {
		return errReturn
	}
	for _, channel := range i.channels {
		if err := i.receive(ctx, channel, nil, true); err != nil {
			return err
		}
	}
	i.accepted = proto.CloneOf(receipt)
	return nil
}

func (i *receiving) WriteChunk(ctx context.Context, chunk *wire.Chunk) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.failed || i.receipt != nil || ctx.Err() != nil || len(chunk.GetData()) == 0 ||
		!knownMessage(chunk.ProtoReflect()) || proto.Size(chunk) > MaxFrameBytes || i.complete[chunk.Sha256] {
		return errReturn
	}
	ref := findBlob(i.accepted, chunk.Sha256)
	data := i.partial[chunk.Sha256]
	if ref == nil || chunk.Offset != int64(len(data)) || int64(len(chunk.Data)) > ref.SizeBytes-chunk.Offset {
		return errReturn
	}
	data = append(data, chunk.Data...)
	if int64(len(data)) < ref.SizeBytes {
		i.partial[chunk.Sha256] = data
		return nil
	}
	delete(i.partial, chunk.Sha256)
	if !classifiedBlob(i.accepted, chunk.Sha256, data) {
		return errReturn
	}
	if err := i.storeBlob(ref, data); err != nil {
		return err
	}
	i.complete[chunk.Sha256] = true
	return nil
}

func references(receipt *wire.Receipt) []*fleetv1.FleetEvidence {
	refs := make([]*fleetv1.FleetEvidence, 0, len(receipt.Artifacts))
	for _, artifact := range receipt.Artifacts {
		refs = append(refs, proto.CloneOf(artifact.Evidence))
	}
	return refs
}

func (i *receiving) Seal(ctx context.Context) (Staged, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.failed || ctx.Err() != nil || i.accepted == nil || len(i.partial) != 0 {
		return Staged{}, errReturn
	}
	for _, artifact := range i.accepted.Artifacts {
		if artifact.Evidence.SizeBytes == 0 && i.storeBlob(artifact.Evidence, nil) != nil {
			return Staged{}, errReturn
		}
	}
	if err := i.seal(i.accepted); err != nil {
		return Staged{}, err
	}
	return Staged{Fence: proto.CloneOf(i.Fence), Receipt: proto.CloneOf(i.receipt), ReceiptSHA256: i.digest,
		Evidence: references(i.receipt)}, nil
}

func committedRef(commit Committed, id string) *fleetv1.FleetEvidence {
	result, readings, receipt := commit.Result, commit.Readings, commit.Receipt
	if result.GetRecordId() == "" || readings.GetRecordId() == "" || result.RequestId != commit.Fence.RequestId ||
		readings.RequestId != commit.Fence.RequestId || !proto.Equal(result.GetResult(), receipt.Result) ||
		!proto.Equal(
			readings.GetReadings(),
			receipt.Readings,
		) || !slices.EqualFunc(result.Evidence, references(receipt),
		func(left, right *fleetv1.FleetEvidence) bool { return proto.Equal(left, right) }) {
		return nil
	}
	for _, ref := range result.Evidence {
		if ref.ArtifactId == id && validSHA256(ref.Sha256) {
			return ref
		}
	}
	return nil
}

func (p privateResults) Open(ctx context.Context, commit Committed, id string) (io.ReadCloser, error) {
	if ctx.Err() != nil || commit.Receipt == nil || !completeFence(commit.Fence) {
		return nil, errReturn
	}
	dir, err := setDirectory(p.root, commit.Fence, false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	seal, err := dir.read(sealName, MaxFrameBytes)
	digest, digestErr := ReceiptSHA256(commit.Fence, commit.Receipt)
	if err != nil || digestErr != nil || outputSHA(seal) != digest {
		return nil, errReturn
	}
	ref := committedRef(commit, id)
	if ref == nil {
		return nil, errReturn
	}
	data, err := dir.read(blobPrefix+ref.Sha256, ref.SizeBytes)
	if err != nil || int64(len(data)) != ref.SizeBytes || outputSHA(data) != ref.Sha256 {
		return nil, errReturn
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

// An Import owns the directory lock through publication. Even after that
// lock drops, a sealed set could be in a pending append. Only a journal
// fence that makes such an append impossible authorizes its removal.
func (p privateResults) Reclaim(ctx context.Context, fence *wire.Fence, journal fleet.Journal) error {
	if journal == nil || ctx.Err() != nil || !completeFence(fence) {
		return errReturn
	}
	dir, err := setDirectory(p.root, fence, false)
	if err != nil {
		return err
	}
	defer dir.Close()
	history, err := journal.ReadFleetHistory(ctx, fence.RequestId)
	if err != nil || history.Request.GetRequestId() != fence.RequestId || ctx.Err() != nil {
		return errReturn
	}
	_, err = dir.stat(sealName)
	if !errors.Is(err, fs.ErrNotExist) && (err != nil || !supersededReturn(history, fence)) {
		return errReturn
	}
	for _, record := range history.Records {
		if record.GetResult().GetAttemptId() == fence.AttemptId {
			return errReturn
		}
	}
	return dir.discard()
}

func supersededReturn(history fleet.History, fence *wire.Fence) bool {
	if history.ValidateLinks() != nil {
		return false
	}
	for _, record := range history.Records {
		if record.GetLease() != nil && record.SupersedesRecordId == fence.LeaseId ||
			record.GetAttempt() != nil && record.SupersedesRecordId == fence.AttemptId {
			return true
		}
	}
	return false
}

func (d outputDir) discard() error {
	names, err := d.Readdirnames(-1)
	if err != nil {
		return errReturn
	}
	for _, name := range names {
		if name == ownerName {
			continue
		}
		if !ownedEntry(name) {
			return errReturn
		}
		info, statErr := d.stat(name)
		if statErr != nil || info.Mode&unix.S_IFMT != unix.S_IFREG || info.Nlink != 1 {
			return errReturn
		}
	}
	for _, name := range names {
		if name != ownerName && unix.Unlinkat(d.fd(), name, 0) != nil {
			return errReturn
		}
	}
	if unix.Unlinkat(d.fd(), ownerName, 0) != nil || d.Sync() != nil {
		return errReturn
	}
	return nil
}

func ownedEntry(name string) bool {
	return name == stdoutName || name == stderrName || name == diagnosticName || name == sealName ||
		name == reviewedSinkFile || name == reviewedSealFile ||
		strings.HasPrefix(name, blobPrefix) && validSHA256(strings.TrimPrefix(name, blobPrefix))
}
