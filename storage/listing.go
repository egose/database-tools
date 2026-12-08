package storage

import (
	"context"
	"sort"

	gcs "cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/s3"
)

const backupListPageSize = 1000

func listBackups(ctx context.Context, prefix string, listPages func(context.Context, func([]BackupObject) bool) error) ([]BackupObject, error) {
	ctx = contextOrBackground(ctx)
	var backups []BackupObject
	err := listPages(ctx, func(objects []BackupObject) bool {
		for _, object := range objects {
			if isEligibleBackupObject(object.Name, prefix) && !object.ModifiedAt.IsZero() {
				backups = append(backups, object)
			}
		}
		return ctx.Err() == nil
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].ModifiedAt.Equal(backups[j].ModifiedAt) {
			return backups[i].Name < backups[j].Name
		}
		return backups[i].ModifiedAt.After(backups[j].ModifiedAt)
	})
	return backups, nil
}

func newS3ListObjectsInput(bucket string, prefix string) *s3.ListObjectsV2Input {
	return &s3.ListObjectsV2Input{
		Bucket:  aws.String(bucket),
		Prefix:  aws.String(prefix),
		MaxKeys: aws.Int64(backupListPageSize),
	}
}

func newAzureListBlobsFlatOptions(prefix string) *container.ListBlobsFlatOptions {
	maxResults := int32(backupListPageSize)
	return &container.ListBlobsFlatOptions{
		Prefix:     &prefix,
		MaxResults: &maxResults,
	}
}

type gcpListObjectsOptions struct {
	Query    *gcs.Query
	PageSize int
}

func newGCPListObjectsOptions(prefix string) gcpListObjectsOptions {
	return gcpListObjectsOptions{
		Query:    &gcs.Query{Prefix: prefix},
		PageSize: backupListPageSize,
	}
}
