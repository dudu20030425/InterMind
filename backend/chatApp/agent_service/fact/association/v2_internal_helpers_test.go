package association

import fv "ai-eino-interview-agent/chatApp/contract/factverification"

func stage55Fix2Topic(version, variant fv.TrustedText) fv.TrustedTopicContext {
	return fv.TrustedTopicContext{
		SnapshotID: "stage55-fix2-topic/v1",
		SourceRef:  "stage55-fix2-question",
		Topic:      fv.TrustedText{Status: fv.Confirmed, Text: "Attention"},
		Version:    version,
		Variant:    variant,
		Prerequisites: fv.TrustedPrerequisites{
			Status: fv.Unconfirmed,
			Texts:  []string{},
		},
	}
}
