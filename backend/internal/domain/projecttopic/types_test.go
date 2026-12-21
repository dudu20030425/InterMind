package projecttopic

import (
	"testing"

	p "ai-eino-interview-agent/internal/domain/project"
)

func TestTopicIdentityDistinguishesSameNameAndDifferentMechanisms(t *testing.T) {
	scope := p.Scope{OwnerID: 1, ProjectID: 2, VersionID: 3}
	profile := DefaultProfile("fixture")
	a := TopicID(scope, profile, "会话处理", []Mechanism{{Name: "Channel 消费", SourceStatus: SourceObserved, EvidenceIDs: []string{"a"}}})
	b := TopicID(scope, profile, "会话处理", []Mechanism{{Name: "数据库事务", SourceStatus: SourceObserved, EvidenceIDs: []string{"b"}}})
	c := TopicID(scope, profile, " 会话处理 ", []Mechanism{{Name: "channel   消费", SourceStatus: SourceObserved, EvidenceIDs: []string{"a"}}})
	if a == b || a != c {
		t.Fatalf("identity a=%s b=%s c=%s", a, b, c)
	}
}

func TestSourceStatusNeverDowngradesObserved(t *testing.T) {
	if got := StrongestStatus(SourceCandidate, SourceDocumented, SourceObserved); got != SourceObserved {
		t.Fatal(got)
	}
	if got := StrongestStatus(SourceCandidate, SourceDocumented); got != SourceDocumented {
		t.Fatal(got)
	}
}

func TestCognitiveDepthIncludesRemember(t *testing.T) {
	if !DepthRemember.Valid() {
		t.Fatal("remember depth is not valid")
	}
}
