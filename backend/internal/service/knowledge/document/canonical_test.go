package document

import (
	domain "ai-eino-interview-agent/internal/domain/knowledge"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestCanonicalGolden(t *testing.T) {
	controls := make([]byte, 32)
	for i := range controls {
		controls[i] = byte(i)
	}
	fields := []string{"中文", "\"", "\\", "<>&/", string(controls), "\u2028\u2029", "", " 内部 空格 "}
	want := `["中文","\"","\\","<>&/","\u0000\u0001\u0002\u0003\u0004\u0005\u0006\u0007\u0008\u0009\u000a\u000b\u000c\u000d\u000e\u000f\u0010\u0011\u0012\u0013\u0014\u0015\u0016\u0017\u0018\u0019\u001a\u001b\u001c\u001d\u001e\u001f","` + "\u2028\u2029" + `",""," 内部 空格 "]`
	b, err := CanonicalEncode(fields)
	if err != nil || string(b) != want {
		t.Fatalf("canonical bytes differ: %v", err)
	}
	if contentHash(string(b)) != "451091619ace95316837230570a9179fc122e4824f0205b623b0d52158f0665d" {
		t.Fatal("special-character SHA-256 differs from independent Python vector")
	}
	for _, v := range [][]string{nil, {}} {
		b, err := CanonicalEncode(v)
		if err != nil || string(b) != "[]" {
			t.Fatal("empty canonical array")
		}
	}
	// No case, whitespace or Unicode normalization, and no separator ambiguity.
	for _, pair := range [][2][]string{
		{{"A"}, {"a"}}, {{"a "}, {"a"}}, {{"é"}, {"e\u0301"}},
		{{"a", "b"}, {`a","b`}}, {{"a,b", "c"}, {"a", "b,c"}},
	} {
		a, _ := CanonicalEncode(pair[0])
		b, _ := CanonicalEncode(pair[1])
		if string(a) == string(b) {
			t.Fatal("canonical identity ambiguity")
		}
	}
}

func TestCanonicalRejectsEncodingAndCapacity(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   []string
		kind error
	}{
		{"invalid_utf8", []string{string([]byte{0xff}), "PRIVATE_MARKER"}, ErrCanonical},
		{"too_many_fields", make([]string, MaxCanonicalFields+1), ErrResourceLimit},
		{"large_field", []string{strings.Repeat("x", MaxCanonicalBytes+1)}, ErrResourceLimit},
		{"escaped_capacity", []string{strings.Repeat("\x00", MaxCanonicalBytes/6+1)}, ErrResourceLimit},
		{"aggregate_capacity", []string{strings.Repeat("x", 40000), strings.Repeat("y", 40000)}, ErrResourceLimit},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, err := CanonicalEncode(tt.in)
			if b != nil || !errors.Is(err, tt.kind) || !errors.Is(err, ErrCanonical) || strings.Contains(err.Error(), "PRIVATE_MARKER") {
				t.Fatal("canonical failure contract")
			}
		})
	}
	b, err := CanonicalEncode([]string{strings.Repeat("x", MaxCanonicalBytes-4)})
	if err != nil || len(b) != MaxCanonicalBytes {
		t.Fatal("canonical exact capacity")
	}
}

func TestDecimalIdentityVectors(t *testing.T) {
	s := domain.KnowledgeScope{Type: domain.PrivateProject, KnowledgeBaseID: "tech", OwnerID: math.MaxUint64, ProjectID: "项目"}
	id, err := documentID(s, "go-spec")
	if err != nil || id != "29f02d411801bab0cde996d1f0a72ae1fe9e286e41f04ace14c8a0c2f66a2df7" {
		t.Fatal("maximum uint64 decimal vector")
	}
	for _, tt := range []struct {
		index int64
		want  domain.ChunkID
	}{
		{0, "79c39fa9d61753d692fd60d4db7f83057238431bb6657a46f66513b262439457"},
		{12, "105d4a63d39f12c02768cf96b6d810703a29e91ef22fd453908eda2e86e86f46"},
	} {
		id, err := chunkID("659c740e05aedeeef83308af8e8905bfe604bec42008e8c666b12628858e5cbe", "structure-aware-v1", tt.index, "01669f032c3806ac66686a0542aa15ee6888484f5c2d7e98c4944cd1c47fdec2")
		if err != nil || id != tt.want {
			t.Fatal("chunk decimal vector")
		}
	}
	if id, err := chunkID("", "", -1, ""); id != "" || !errors.Is(err, ErrInput) {
		t.Fatal("negative chunk index accepted")
	}
}
