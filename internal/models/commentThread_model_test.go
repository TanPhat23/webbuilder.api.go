package models

import (
	"math"
	"testing"
)

func TestCommentThreadTableNames(t *testing.T) {
	if got := (CommentThread{}).TableName(); got != `public."CommentThread"` {
		t.Fatalf("CommentThread.TableName() = %q, want public.\"CommentThread\"", got)
	}
	if got := (CommentMessage{}).TableName(); got != `public."CommentMessage"` {
		t.Fatalf("CommentMessage.TableName() = %q, want public.\"CommentMessage\"", got)
	}
}

func TestValidateCommentAnchor(t *testing.T) {
	okOx := 0.5
	okOy := 0.25
	okWidth := 1440
	badHigh := 1.2
	badNeg := -0.1
	badWidth := 0

	cases := []struct {
		name    string
		anchor  CommentAnchorInput
		wantErr bool
	}{
		{
			name:    "valid page anchor",
			anchor:  CommentAnchorInput{AnchorType: AnchorTypePage, X: 120, Y: 340, AnchorWidth: &okWidth},
			wantErr: false,
		},
		{
			name: "valid element anchor",
			anchor: CommentAnchorInput{
				AnchorType: AnchorTypeElement,
				ElementID:  strPtr("el-1"),
				X:          100,
				Y:          200,
				OffsetX:    &okOx,
				OffsetY:    &okOy,
				AnchorWidth: &okWidth,
			},
			wantErr: false,
		},
		{
			name:    "invalid anchor type",
			anchor:  CommentAnchorInput{AnchorType: AnchorType("floating"), X: 10, Y: 10},
			wantErr: true,
		},
		{
			name:    "element anchor missing elementId",
			anchor:  CommentAnchorInput{AnchorType: AnchorTypeElement, X: 10, Y: 10, OffsetX: &okOx, OffsetY: &okOy},
			wantErr: true,
		},
		{
			name: "element anchor offset > 1",
			anchor: CommentAnchorInput{
				AnchorType: AnchorTypeElement,
				ElementID:  strPtr("el-1"),
				OffsetX:    &badHigh,
				OffsetY:    &okOy,
			},
			wantErr: true,
		},
		{
			name: "element anchor offset < 0",
			anchor: CommentAnchorInput{
				AnchorType: AnchorTypeElement,
				ElementID:  strPtr("el-1"),
				OffsetX:    &okOx,
				OffsetY:    &badNeg,
			},
			wantErr: true,
		},
		{
			name:    "non-finite X coordinate",
			anchor:  CommentAnchorInput{AnchorType: AnchorTypePage, X: math.NaN(), Y: 10},
			wantErr: true,
		},
		{
			name:    "negative Y coordinate",
			anchor:  CommentAnchorInput{AnchorType: AnchorTypePage, X: 10, Y: -5},
			wantErr: true,
		},
		{
			name:    "non-positive anchorWidth",
			anchor:  CommentAnchorInput{AnchorType: AnchorTypePage, X: 10, Y: 10, AnchorWidth: &badWidth},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateCommentAnchor(tc.anchor)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func strPtr(s string) *string { return &s }
