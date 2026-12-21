package indexing

import (
	"context"
	"errors"

	"github.com/milvus-io/milvus-sdk-go/v2/client"
	"github.com/milvus-io/milvus-sdk-go/v2/entity"
)

type UpsertSDKClient interface {
	SDKClient
	Upsert(context.Context, string, string, ...entity.Column) (entity.Column, error)
}

var _ UpsertSDKClient = (client.Client)(nil)

type BoundUpsertClient struct {
	Database string
	Client   UpsertSDKClient
}

func (s *ManagedService) writeFrozen(ctx context.Context, g GenerationState, out ManagedResult, missing map[string]bool) (ManagedResult, error) {
	if !ownsExecution(out) || !out.State.Running {
		return out, ErrBusy
	}
	a, ok := approvalFor(g.Manifest, out.State.DocumentID)
	if !ok || out.State.PlanDigest != out.State.Plan.Digest || validatePlan(out.State.Plan, g.Manifest, a) != nil {
		return out, ErrPlan
	}
	for i := range out.State.Batches {
		if err := contextError(ctx); err != nil {
			return out, err
		}
		b := out.State.Batches[i]
		rows := out.State.Plan.Records[b.Start:b.End]
		if missing != nil {
			needed := false
			for _, r := range rows {
				needed = needed || missing[string(r.ChunkID)]
			}
			if !needed {
				c := taskChange(out.State, SetBatchVerified)
				c.Batch = i
				c.Proof = out.State.PlanDigest
				var err error
				out, err = s.apply(ctx, out, c)
				if err != nil {
					return out, err
				}
				continue
			}
		}
		c := taskChange(out.State, SetIntent)
		c.Batch = i
		var err error
		out, err = s.apply(ctx, out, c)
		if err != nil {
			return out, err
		}
		if err := contextError(ctx); err != nil {
			return out, err
		}
		rs := privateRecords(rows)
		cols := sdkColumns(rs, g.Manifest.Profile.Dimension)
		if err := contextError(ctx); err != nil {
			return out, err
		}
		ack, writeErr := s.bound.Client.Upsert(ctx, g.Manifest.Collection, "", cols...)
		if writeErr != nil || !validAck(ack, rs) {
			cause := safeError(ErrWrite, writeErr, ctx)
			if contextError(ctx) == nil {
				c = taskChange(out.State, SetUnknown)
				c.Batch = i
				updated, jerr := s.apply(ctx, out, c)
				out = updated
				if jerr != nil {
					return out, errors.Join(cause, jerr)
				}
			}
			return out, cause
		}
		out.SDKConfirmedBatches = append(out.SDKConfirmedBatches, i)
		if err := contextError(ctx); err != nil {
			return out, err
		}
		c = taskChange(out.State, SetAcknowledged)
		c.Batch = i
		out, err = s.apply(ctx, out, c)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}
