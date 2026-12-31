// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	"github.com/openeverest/openeverest/backupstorageclasses/v2/s3"
	s3client "github.com/openeverest/openeverest/backupstorageclasses/v2/s3/client"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

func (*provider) SyncBackup(c *controller.Context, backup *backupv1.Backup) (controller.BackupExecutionStatus, error) {
	if backup.Status.State != backupv1.BackupStateRunning {
		now := metav1.NewTime(time.Now())
		return controller.BackupExecutionStatus{
			State:     backupv1.BackupStateRunning,
			Message:   "test backup is waiting for its next reconcile",
			StartedAt: &now,
		}, nil
	}

	storage, err := c.BackupStorage(backup.Spec.StorageRef.Name)
	if err != nil {
		return controller.BackupExecutionStatus{}, err
	}
	client, bucket, err := s3Client(c, storage)
	if err != nil {
		return controller.BackupExecutionStatus{}, err
	}
	key, err := backupObjectKey(c, backup, storage)
	if err != nil {
		return controller.BackupExecutionStatus{}, err
	}

	payload := backupPayload(backup.Name)
	if _, err := client.PutObject(c.Context(), &awss3.PutObjectInput{
		Bucket:      aws.String(bucket),
		Key:         aws.String(key),
		Body:        strings.NewReader(payload),
		ContentType: aws.String("text/plain"),
	}); err != nil {
		return controller.BackupExecutionStatus{}, fmt.Errorf("write backup object %q: %w", key, err)
	}

	now := metav1.NewTime(time.Now())
	startedAt := backup.Status.StartedAt
	if startedAt == nil {
		startedAt = &now
	}
	return controller.BackupExecutionStatus{
		State:       backupv1.BackupStateSucceeded,
		Message:     "test backup object written",
		StartedAt:   startedAt,
		CompletedAt: &now,
		Size:        resource.NewQuantity(int64(len(payload)), resource.BinarySI),
	}, nil
}

func restoreWaitingStatus(restore *backupv1.Restore) (controller.RestoreExecutionStatus, bool) {
	if restore.Status.State == backupv1.RestoreStateRunning {
		return controller.RestoreExecutionStatus{}, false
	}
	now := metav1.NewTime(time.Now())
	return controller.RestoreExecutionStatus{
		State:     backupv1.RestoreStateRunning,
		Message:   "test restore is waiting for its next reconcile",
		StartedAt: &now,
	}, true
}

func (*provider) SyncRestore(c *controller.Context, restore *backupv1.Restore) (controller.RestoreExecutionStatus, error) {
	if status, waiting := restoreWaitingStatus(restore); waiting {
		return status, nil
	}

	source, status, err := sourceBackup(c, restore)
	if err != nil {
		return controller.RestoreExecutionStatus{}, err
	}
	if status.State != "" {
		return status, nil
	}

	storage, err := c.BackupStorage(source.Spec.StorageRef.Name)
	if err != nil {
		return controller.RestoreExecutionStatus{}, err
	}
	client, bucket, err := s3Client(c, storage)
	if err != nil {
		return controller.RestoreExecutionStatus{}, err
	}
	key, err := backupObjectKey(c, source, storage)
	if err != nil {
		return controller.RestoreExecutionStatus{}, err
	}

	object, err := client.GetObject(c.Context(), &awss3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return controller.RestoreExecutionStatus{}, fmt.Errorf("read source backup object %q: %w", key, err)
	}
	payload, readErr := io.ReadAll(object.Body)
	closeErr := object.Body.Close()
	if readErr != nil {
		return controller.RestoreExecutionStatus{}, fmt.Errorf("read source backup object body %q: %w", key, readErr)
	}
	if closeErr != nil {
		return controller.RestoreExecutionStatus{}, fmt.Errorf("close source backup object body %q: %w", key, closeErr)
	}
	if string(payload) != backupPayload(source.Name) {
		return controller.RestoreExecutionStatus{
			State:   backupv1.RestoreStateFailed,
			Message: fmt.Sprintf("source backup object %q did not contain the expected payload", key),
		}, nil
	}

	now := metav1.NewTime(time.Now())
	startedAt := restore.Status.StartedAt
	if startedAt == nil {
		startedAt = &now
	}
	return controller.RestoreExecutionStatus{
		State:       backupv1.RestoreStateSucceeded,
		Message:     "test backup object read",
		StartedAt:   startedAt,
		CompletedAt: &now,
	}, nil
}

func sourceBackup(c *controller.Context, restore *backupv1.Restore) (*backupv1.Backup, controller.RestoreExecutionStatus, error) {
	if restore.Spec.DataSource.Type != backupv1.DataSourceTypeBackup || restore.Spec.DataSource.Backup == nil {
		return nil, controller.RestoreExecutionStatus{
			State:   backupv1.RestoreStateFailed,
			Message: "the test provider restores from Backup data sources only",
		}, nil
	}

	source := &backupv1.Backup{}
	if err := c.Client().Get(c.Context(), types.NamespacedName{
		Namespace: restore.Namespace,
		Name:      restore.Spec.DataSource.Backup.BackupRef.Name,
	}, source); err != nil {
		return nil, controller.RestoreExecutionStatus{}, fmt.Errorf("get source Backup: %w", err)
	}
	if source.Status.State != backupv1.BackupStateSucceeded {
		return nil, controller.RestoreExecutionStatus{
			State:   backupv1.RestoreStateFailed,
			Message: fmt.Sprintf("source Backup %q has not succeeded", source.Name),
		}, nil
	}
	return source, controller.RestoreExecutionStatus{}, nil
}

func (*provider) CleanupBackup(c *controller.Context, backup *backupv1.Backup) (bool, error) {
	if c.ShouldRetainBackupData(backup) {
		return true, nil
	}

	storage, err := c.BackupStorage(backup.Spec.StorageRef.Name)
	if err != nil {
		return false, err
	}
	client, bucket, err := s3Client(c, storage)
	if err != nil {
		return false, err
	}
	key, err := backupObjectKey(c, backup, storage)
	if err != nil {
		return false, err
	}
	if _, err := client.DeleteObject(c.Context(), &awss3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	}); err != nil {
		return false, fmt.Errorf("delete backup object %q: %w", key, err)
	}
	return true, nil
}

func (*provider) CleanupRestore(*controller.Context, *backupv1.Restore) (bool, error) {
	return true, nil
}

func s3Client(c *controller.Context, storage *backupv1.BackupStorage) (*awss3.Client, string, error) {
	settings, err := c.BackupStorageSettings(storage)
	if err != nil {
		return nil, "", fmt.Errorf("read BackupStorage settings: %w", err)
	}
	params, credentials, err := s3.DecodeStorage(
		s3.Location{Bucket: settings.Bucket, Prefix: settings.Prefix},
		settings.Parameters,
		settings.AuthMode,
		settings.Credentials,
	)
	if err != nil {
		return nil, "", fmt.Errorf("decode BackupStorage settings: %w", err)
	}
	tlsConfig, err := controller.BackupStorageTLSConfig(c.Context(), c.Client(), storage)
	if err != nil {
		return nil, "", fmt.Errorf("read BackupStorage TLS settings: %w", err)
	}
	return s3client.New(params, credentials, tlsConfig), settings.Bucket, nil
}

func backupObjectKey(c *controller.Context, backup *backupv1.Backup, storage *backupv1.BackupStorage) (string, error) {
	location := c.BackupLocation(backup, storage)
	if location == "" {
		return "", fmt.Errorf("backup %q has no recorded storage path", backup.Name)
	}
	return path.Join(location, backup.Name, "payload"), nil
}

func backupPayload(name string) string {
	return "openeverest-e2e-provider backup " + name
}
