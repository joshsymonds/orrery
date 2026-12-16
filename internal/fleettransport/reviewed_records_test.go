package fleettransport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// recordsOutput is the authorized private mapping for the reviewed records stream.
func recordsOutput(maxBytes int64) ReviewedOutput {
	return ReviewedOutput{
		Path:     "out/records.bin",
		Delivery: wire.Delivery_DELIVERY_RETURN,
		Private:  "members/" + reviewedrecords.Name,
		MaxBytes: maxBytes,
	}
}

// recordsFixture is the reviewed fixture with the records stream authorized and
// the approved required members materialized. Tests then place the stream.
func recordsFixture(t *testing.T, authorize bool) isoCase {
	t.Helper()
	rc := isoFixture(t.Context(), t)
	if authorize {
		rc.binding.Outputs = append(rc.binding.Outputs, recordsOutput(4096))
		rc.reissue(t)
	}
	members := filepath.Join(rc.installed.Reports, "members")
	writeRecordsFile(t, filepath.Join(members, "a"), []byte("member-bytes"))
	writeRecordsFile(t, filepath.Join(members, "probe"), []byte("reviewed"))
	return rc
}

func writeRecordsFile(t *testing.T, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// records encodes a stream with the codec, so every valid case is framed the
// way the approved reporter writes it.
func records(t *testing.T, entries ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, entry := range entries {
		if err := reviewedrecords.Append(&buf, entry[0], []byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func recordsPath(rc isoCase) string {
	return filepath.Join(rc.installed.Reports, "members", reviewedrecords.Name)
}

func TestCollectReviewedRecordsStream(t *testing.T) {
	result := []byte("result-bytes")

	t.Run("valid-stream-is-collected-exactly", func(t *testing.T) {
		rc := recordsFixture(t, true)
		stream := records(t, [2]string{"one.json", `{"n":1}`}, [2]string{"two.txt", "two"})
		writeRecordsFile(t, recordsPath(rc), stream)
		files, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
		if err != nil {
			t.Fatalf("valid records stream refused: %v", err)
		}
		if !bytes.Equal(files["out/records.bin"], stream) {
			t.Fatalf("collected bytes differ from the stream: %x", files["out/records.bin"])
		}
	})

	t.Run("bad-framing-refused", func(t *testing.T) {
		stream := records(t, [2]string{"one.json", `{"n":1}`}, [2]string{"two.txt", "two"})
		overflow := make([]byte, 0, 10+3)
		overflow = binary.BigEndian.AppendUint16(overflow, 3)
		overflow = binary.BigEndian.AppendUint64(overflow, 1<<62)
		overflow = append(overflow, "abc"...)
		cases := map[string][]byte{
			"truncated-payload": stream[:len(stream)-2],
			"trailing-junk":     append(append([]byte{}, stream...), 0, 1, 2),
			"declared-overflow": overflow,
			"empty-name":        {0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 'x'},
		}
		for name, data := range cases {
			t.Run(name, func(t *testing.T) {
				rc := recordsFixture(t, true)
				writeRecordsFile(t, recordsPath(rc), data)
				_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
				if !errors.Is(err, errReturn) {
					t.Fatalf("bad framing collected: %v", err)
				}
			})
		}
	})

	t.Run("nested-dump-refused", func(t *testing.T) {
		elf := append([]byte("\x7fELF"), make([]byte, 14)...)
		elf[16] = 4
		cases := map[string][]byte{
			"elf-core-payload":     elf,
			"minidump-payload":     []byte("MDMP-core"),
			"java-profile-payload": []byte("JAVA PROFILE 1.0.2"),
		}
		for name, dump := range cases {
			t.Run(name, func(t *testing.T) {
				rc := recordsFixture(t, true)
				// The outer file starts with a record header, so only the per-payload check sees the dump.
				stream := records(t, [2]string{"ok.json", `{"fine":true}`}, [2]string{"core", string(dump)})
				if dumpContent(stream) {
					t.Fatal("test premise broken: the whole stream is dump-shaped")
				}
				writeRecordsFile(t, recordsPath(rc), stream)
				_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
				if !errors.Is(err, errReturn) {
					t.Fatalf("nested dump collected: %v", err)
				}
			})
		}
	})

	t.Run("secret-in-payload-refused", func(t *testing.T) {
		rc := recordsFixture(t, true)
		stream := records(t, [2]string{"ok.json", `{"fine":true}`},
			[2]string{"env.txt", "token=ambient-credential-canary"})
		writeRecordsFile(t, recordsPath(rc), stream)
		_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
		if !errors.Is(err, errReturn) {
			t.Fatalf("secret inside a payload collected: %v", err)
		}
	})

	t.Run("secret-named-by-policy-refused-per-payload", func(t *testing.T) {
		rc := recordsFixture(t, true)
		stream := records(t, [2]string{"note.txt", "contains the marker project-marker"})
		writeRecordsFile(t, recordsPath(rc), stream)
		_, err := collectReviewed(rc.installed, rc.binding, result, [][]byte{[]byte("project-marker")})
		if !errors.Is(err, errReturn) {
			t.Fatalf("policy secret inside a payload collected: %v", err)
		}
	})

	t.Run("unauthorized-stream-refused", func(t *testing.T) {
		t.Run("not-declared", func(t *testing.T) {
			rc := recordsFixture(t, false)
			writeRecordsFile(t, recordsPath(rc), records(t, [2]string{"ok.json", "{}"}))
			_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
			if !errors.Is(err, errReturn) {
				t.Fatalf("undeclared records stream collected: %v", err)
			}
		})
		t.Run("declared-under-other-private-name", func(t *testing.T) {
			rc := recordsFixture(t, false)
			rc.binding.Outputs = append(rc.binding.Outputs, ReviewedOutput{
				Path:     "out/records.bin",
				Delivery: wire.Delivery_DELIVERY_RETURN,
				Private:  "members/records",
				MaxBytes: 4096,
			})
			rc.reissue(t)
			writeRecordsFile(t, recordsPath(rc), records(t, [2]string{"ok.json", "{}"}))
			_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
			if !errors.Is(err, errReturn) {
				t.Fatalf("stream under an unauthorized name collected: %v", err)
			}
		})
	})

	t.Run("stream-over-its-own-limit-refused", func(t *testing.T) {
		rc := recordsFixture(t, false)
		rc.binding.Outputs = append(rc.binding.Outputs, recordsOutput(8))
		rc.reissue(t)
		writeRecordsFile(t, recordsPath(rc), records(t, [2]string{"ok.json", "{\"more\":true}"}))
		_, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets())
		if !errors.Is(err, errReturn) {
			t.Fatalf("oversize stream collected: %v", err)
		}
	})

	t.Run("symlinked-stream-refused", func(t *testing.T) {
		rc := recordsFixture(t, true)
		outside := filepath.Join(t.TempDir(), "outside")
		writeRecordsFile(t, outside, records(t, [2]string{"ok.json", "{}"}))
		if err := os.Symlink(outside, recordsPath(rc)); err != nil {
			t.Fatal(err)
		}
		if _, err := collectReviewed(rc.installed, rc.binding, result, isoPolicySecrets()); err == nil {
			t.Fatal("symlinked records stream collected")
		}
	})
}
