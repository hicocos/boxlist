package s3

import (
	"context"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/s3"
)

type objectScanner struct {
	client      *s3.S3
	bucket      string
	prefix      string
	placeholder string
	v2          bool
}

func (s objectScanner) scan(ctx context.Context) (map[string]int64, error) {
	sizes := map[string]int64{s.prefix: 0}
	err := s.walk(ctx, func(objects []*s3.Object) error {
		for _, obj := range objects {
			if obj.Key == nil || obj.Size == nil || *obj.Size < 0 {
				return fmt.Errorf("invalid object in S3 list response")
			}
			addFolderSizes(sizes, s.prefix, *obj.Key, s.placeholder, *obj.Size)
		}
		return nil
	})
	return sizes, err
}

// Flat listings deliberately omit Delimiter to include all descendants.
func (s objectScanner) walk(ctx context.Context, visit func([]*s3.Object) error) error {
	var cursor string
	for {
		requestCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		objects, next, truncated, err := s.page(requestCtx, cursor)
		cancel()
		if err != nil {
			return err
		}
		if err := visit(objects); err != nil {
			return err
		}
		if !truncated {
			return nil
		}
		if next == "" || next == cursor {
			return fmt.Errorf("S3 list response did not advance its pagination cursor")
		}
		cursor = next
	}
}

func (s objectScanner) page(ctx context.Context, cursor string) ([]*s3.Object, string, bool, error) {
	if s.v2 {
		input := &s3.ListObjectsV2Input{Bucket: &s.bucket, Prefix: &s.prefix, MaxKeys: aws.Int64(1000)}
		if cursor != "" {
			input.ContinuationToken = &cursor
		}
		response, err := s.client.ListObjectsV2WithContext(ctx, input)
		if err != nil {
			return nil, "", false, err
		}
		if response.IsTruncated == nil {
			return nil, "", false, fmt.Errorf("S3 list response did not specify whether it was truncated")
		}
		return response.Contents, aws.StringValue(response.NextContinuationToken), aws.BoolValue(response.IsTruncated), nil
	}
	input := &s3.ListObjectsInput{Bucket: &s.bucket, Prefix: &s.prefix, MaxKeys: aws.Int64(1000)}
	if cursor != "" {
		input.Marker = &cursor
	}
	response, err := s.client.ListObjectsWithContext(ctx, input)
	if err != nil {
		return nil, "", false, err
	}
	if response.IsTruncated == nil {
		return nil, "", false, fmt.Errorf("S3 list response did not specify whether it was truncated")
	}
	next := aws.StringValue(response.NextMarker)
	// S3 v1 can omit NextMarker when no delimiter is set.
	if next == "" && len(response.Contents) != 0 {
		next = aws.StringValue(response.Contents[len(response.Contents)-1].Key)
	}
	return response.Contents, next, aws.BoolValue(response.IsTruncated), nil
}
