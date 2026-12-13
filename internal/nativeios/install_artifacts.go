package nativeios

import (
	"context"
	"errors"
	"path/filepath"
)

type InstallArtifacts struct {
	TaskDirectory, PayloadManifest, RestoreDirectory string
	APFSHelper                                       string
}

type ArtifactReport struct {
	Model          string `json:"model"`
	Version        string `json:"version"`
	Build          string `json:"build"`
	Files          int    `json:"files"`
	Bytes          int64  `json:"bytes"`
	ManifestSHA256 string `json:"manifest_sha256"`
	RestoreSHA256  string `json:"restore_sha256"`
}

// VerifyInstallArtifacts checks files against the task's firmware without
// opening the VM, loading connection settings or creating a checkpoint.
func VerifyInstallArtifacts(ctx context.Context, a InstallArtifacts) (ArtifactReport, error) {
	_, report, err := a.verify(ctx, nil)
	return report, err
}

func (a InstallArtifacts) verify(ctx context.Context, task *Inputs) (InstallPayload, ArtifactReport, error) {
	var empty InstallPayload
	var report ArtifactReport
	if err := ctx.Err(); err != nil {
		return empty, report, err
	}
	if !absolute(a.TaskDirectory) || !absolute(a.PayloadManifest) || !absolute(a.RestoreDirectory) {
		return empty, report, errors.New("验收需要任务目录、安装清单和恢复目录的绝对路径")
	}
	var payload InstallPayload
	hash, err := readPayloadJSON(a.PayloadManifest, &payload)
	if err != nil {
		return empty, report, err
	}
	if err := checkInstallFirmware(ctx, a.TaskDirectory, a.RestoreDirectory, payload); err != nil {
		return empty, report, err
	}
	// A bound installation must also match the original task selection.
	model, version := "iPhone17,3", payload.Version
	if task != nil {
		model, version = task.Model, task.Version
	}
	if err := CheckInstallPayload(ctx, filepath.Dir(a.PayloadManifest), payload, model, version, a.APFSHelper); err != nil {
		return empty, report, err
	}
	_, restore, err := treeDigest(ctx, a.RestoreDirectory)
	if err != nil {
		return empty, report, err
	}
	_, current, err := readPayloadDocument(a.PayloadManifest)
	if err != nil {
		return empty, report, err
	}
	if err := ctx.Err(); err != nil {
		return empty, report, err
	}
	if current != hash {
		return empty, report, errors.New("安装清单在校验期间发生变化")
	}
	report = ArtifactReport{
		Model: payload.Model, Version: payload.Version, Build: payload.Build,
		Files: len(payload.Files), ManifestSHA256: hash, RestoreSHA256: restore,
	}
	for _, file := range payload.Files {
		report.Bytes += file.Bytes
	}
	return payload, report, nil
}
