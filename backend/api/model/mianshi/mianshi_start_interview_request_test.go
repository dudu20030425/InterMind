package mianshi

import (
	"testing"

	"github.com/apache/thrift/lib/go/thrift"
)

func TestMianshiStartInterviewRequestJobDescriptionThriftRoundTrip(t *testing.T) {
	jobDescription := "负责 Agent 与 RAG 平台"
	expected := &MianshiStartInterviewRequest{
		Type: "专项面试", Domain: "Python", Difficulty: "advanced",
		JobDescription: &jobDescription,
	}
	writer := thrift.NewTMemoryBuffer()
	if err := expected.Write(thrift.NewTBinaryProtocol(writer, false, true)); err != nil {
		t.Fatal(err)
	}
	reader := thrift.NewTMemoryBuffer()
	if _, err := reader.Write(writer.Bytes()); err != nil {
		t.Fatal(err)
	}
	var actual MianshiStartInterviewRequest
	if err := actual.Read(thrift.NewTBinaryProtocol(reader, false, true)); err != nil {
		t.Fatal(err)
	}
	if actual.JobDescription == nil || *actual.JobDescription != jobDescription {
		t.Fatalf("field 10 round trip=%+v", actual.JobDescription)
	}
}
