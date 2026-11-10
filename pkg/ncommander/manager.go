package ncommander

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"google.golang.org/api/drive/v3"
)

// Manager is the top-level facade coordinating sources, remote connections, and operations
type Manager struct {
	localSource    *LocalFileSource
	gdriveSource   *GDriveFileSource
	gdriveSources  map[string]*GDriveFileSource
	remoteSources  map[string]FileSource
	transferEngine *TransferEngine
	logger         func(string, string)
	mu             sync.RWMutex
}

func NewManager(driveSrv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *Manager {
	m := &Manager{
		localSource:    NewLocalFileSource(),
		gdriveSource:   NewGDriveFileSource(driveSrv),
		gdriveSources:  make(map[string]*GDriveFileSource),
		remoteSources:  make(map[string]FileSource),
		transferEngine: NewTransferEngine(logger, eventEmitter),
		logger:         logger,
	}
	m.transferEngine.SourceResolver = m.GetSource
	// WP7 review: a trashed orphan folder may be cached by another Drive
	// source instance of the same account (default source vs. per account).
	m.transferEngine.afterDriveTrash = m.InvalidateAllGDriveCaches
	return m
}

func (m *Manager) SetDriveService(srv *drive.Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gdriveSource.SetService(srv)
}

func (m *Manager) RegisterGDriveAccount(accountID, email string, srv *drive.Service) *GDriveFileSource {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := NewGDriveFileSourceWithAccount(srv, accountID, email)
	m.gdriveSources[accountID] = src
	return src
}

func (m *Manager) UnregisterGDriveAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.gdriveSources, accountID)
}

// InvalidateAllGDriveCaches clears folder ID and index caches for all registered Google Drive sources
func (m *Manager) InvalidateAllGDriveCaches() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.gdriveSource != nil {
		m.gdriveSource.InvalidateCache()
	}
	for _, src := range m.gdriveSources {
		if src != nil {
			src.InvalidateCache()
		}
	}
}

func (m *Manager) SetCallbacks(logger func(string, string), eventEmitter func(string, interface{})) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logger = logger
	m.transferEngine.Logger = logger
	m.transferEngine.EventEmitter = eventEmitter
}

func (m *Manager) RegisterRemoteProfile(profile config.RemoteServerProfile) FileSource {
	m.mu.Lock()
	defer m.mu.Unlock()

	var src FileSource
	if strings.EqualFold(profile.Protocol, "sftp") {
		src = NewSFTPFileSource(profile)
	} else {
		src = NewFTPFileSource(profile)
	}

	m.remoteSources[profile.ID] = src
	if profile.Protocol != "" {
		m.remoteSources[strings.ToLower(profile.Protocol)] = src
	}
	return src
}

func (m *Manager) RemoveRemoteProfile(profileID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.remoteSources, profileID)
}

func (m *Manager) TestConnection(ctx context.Context, profile config.RemoteServerProfile) (bool, error) {
	var src FileSource
	if strings.EqualFold(profile.Protocol, "sftp") {
		sftpSrc := NewSFTPFileSource(profile)
		defer sftpSrc.Close()
		src = sftpSrc
	} else {
		ftpSrc := NewFTPFileSource(profile)
		defer ftpSrc.Close()
		src = ftpSrc
	}

	root := profile.RootPath
	if root == "" {
		root = "/"
	}
	_, err := src.List(ctx, root)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) GetSource(kind string) (FileSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k := strings.ToLower(kind)
	switch k {
	case string(SourceLocal):
		return m.localSource, nil
	case string(SourceGDrive):
		return m.gdriveSource, nil
	default:
		if strings.HasPrefix(k, "gdrive:") {
			accID := strings.TrimPrefix(kind, "gdrive:")
			if accID == "" || accID == "default" {
				return m.gdriveSource, nil
			}
			if src, ok := m.gdriveSources[accID]; ok {
				return src, nil
			}
			for id, src := range m.gdriveSources {
				if strings.EqualFold(id, accID) {
					return src, nil
				}
			}
			return nil, fmt.Errorf("Google Drive hesabı bulunamadı: %s", accID)
		}
		if src, ok := m.remoteSources[kind]; ok {
			return src, nil
		}
		if src, ok := m.remoteSources[k]; ok {
			return src, nil
		}
		return nil, fmt.Errorf("tanımsız veya yapılandırılmamış dosya kaynağı: %s", kind)
	}
}

func (m *Manager) GetDrives() []FileEntry {
	return GetDrives()
}

func (m *Manager) ResolveGDriveFolderID(ctx context.Context, virtualPath string) (string, error) {
	if m.gdriveSource == nil {
		return "", fmt.Errorf("Google Drive servisi bağlı değil")
	}
	return m.gdriveSource.ResolveFolderID(ctx, virtualPath)
}

func (m *Manager) ListEntries(ctx context.Context, sourceKind string, targetPath string) ([]FileEntry, error) {
	if sourceKind == string(SourceLocal) && IsArchivePath(targetPath) {
		archiveFile, innerPath := SplitArchivePath(targetPath)
		return ListArchiveEntries(archiveFile, innerPath)
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return src.List(ctx, targetPath)
}

func (m *Manager) StartTransfer(
	ctx context.Context,
	op OperationType,
	srcKind string,
	items []string,
	targetKind string,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
) error {
	src, err := m.GetSource(srcKind)
	if err != nil {
		return err
	}
	tgt, err := m.GetSource(targetKind)
	if err != nil {
		return err
	}

	m.transferEngine.StartTransfer(ctx, op, src, items, tgt, targetDir, conflict, workerCount, maxSpeedMBps)
	return nil
}

// startTransferSkipping resolves the sources like StartTransfer and starts a
// job that skips the source paths in completed (resume of a halted job).
func (m *Manager) startTransferSkipping(ctx context.Context, op OperationType, srcKind string, items []string,
	targetKind string, targetDir string, conflict ConflictAction, workerCount int, maxSpeedMBps int,
	completed map[string]struct{}) error {
	src, err := m.GetSource(srcKind)
	if err != nil {
		return err
	}
	tgt, err := m.GetSource(targetKind)
	if err != nil {
		return err
	}
	m.transferEngine.StartTransferSkipping(ctx, op, src, items, tgt, targetDir, conflict, workerCount, maxSpeedMBps, completed)
	return nil
}

func (m *Manager) IsRunning() bool {
	if m.transferEngine != nil {
		return m.transferEngine.IsRunning()
	}
	return false
}

func (m *Manager) Pause() {
	m.transferEngine.Pause()
}

func (m *Manager) Resume() {
	m.transferEngine.Resume()
}

func (m *Manager) Stop() {
	m.transferEngine.Stop()
}

func (m *Manager) Cancel() {
	m.transferEngine.Stop()
}

// CancelActiveJob cancels only the currently running active transfer job, moving to the next queued job
func (m *Manager) CancelActiveJob() {
	if m.transferEngine != nil {
		m.transferEngine.CancelActiveJob()
	}
}

// CancelAllJobs cancels the active transfer job and clears all queued transfers
func (m *Manager) CancelAllJobs() {
	if m.transferEngine != nil {
		m.transferEngine.CancelAllJobs()
	}
}

// ResumeCircuitBreaker manually skips remaining cooldown and immediately enters HALF_OPEN Canary mode
func (m *Manager) ResumeCircuitBreaker() {
	if m.transferEngine != nil {
		m.transferEngine.ResumeCircuitBreaker()
	}
}

// RetryFailedItems retrieves all failed items for jobID and enqueues them as a new transfer job
func (m *Manager) RetryFailedItems(jobID string) error {
	if m.transferEngine == nil {
		return fmt.Errorf("aktarım motoru başlatılmamış")
	}
	return m.transferEngine.RetryFailedItems(jobID)
}

// CancelQueueJob cancels a specific job by ID (either active or waiting in queue)
func (m *Manager) CancelQueueJob(jobID string) error {
	if m.transferEngine != nil {
		return m.transferEngine.CancelQueueJob(jobID)
	}
	return nil
}

// ReorderQueue moves a waiting queued job to newIndex and updates priorities
func (m *Manager) ReorderQueue(jobID string, newIndex int) error {
	if m.transferEngine != nil {
		return m.transferEngine.ReorderQueue(jobID, newIndex)
	}
	return nil
}

// InitQueueDB initializes the persistent SQLite WAL queue database and attaches it to the transfer engine
func (m *Manager) InitQueueDB(dbPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		return err
	}
	m.transferEngine.SetQueueDB(qdb)
	return nil
}

// GetQueueDB returns the persistent SQLite queue database
func (m *Manager) GetQueueDB() *QueueDB {
	if m == nil || m.transferEngine == nil {
		return nil
	}
	return m.transferEngine.GetQueueDB()
}

// GetPendingJobs returns all jobs currently marked as PENDING in SQLite
func (m *Manager) GetPendingJobs() ([]TransferJobRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetPendingJobs()
}

// GetJobPreview retrieves an ephemeral shallow preview of items for a pending or running transfer job
func (m *Manager) GetJobPreview(jobID string) (*QueuePreviewResult, error) {
	if m == nil || m.transferEngine == nil {
		return nil, fmt.Errorf("transfer motoru başlatılmamış")
	}
	return m.transferEngine.GetJobPreview(jobID)
}

// GetFailedItems returns all failed items for a specific job or all failed items from SQLite
func (m *Manager) GetFailedItems(jobID string) ([]QueueItemRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetFailedItems(jobID)
}

// GetUnfinishedJobs returns pending or running jobs from previous sessions
func (m *Manager) GetUnfinishedJobs() ([]TransferJobRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetUnfinishedJobs()
}

// ClearUnfinishedJobs clears all jobs from the persistent SQLite queue database
func (m *Manager) ClearUnfinishedJobs() error {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil
	}
	return qdb.ClearAllJobs()
}

// ResumeUnfinishedJobs iterates through unfinished jobs from SQLite and enqueues them for execution
func (m *Manager) ResumeUnfinishedJobs(ctx context.Context) error {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return fmt.Errorf("kuyruk veritabanı başlatılmamış")
	}

	jobs, err := qdb.GetUnfinishedJobs()
	if err != nil {
		return err
	}

	for _, j := range jobs {
		details, items := ParseQueueItemsJSON(j.ItemsJSON)
		if len(items) == 0 {
			if m.logger != nil {
				m.logger("ERROR", fmt.Sprintf("NCommander: Kurtarılan iş JSON ayrıştırılamadı (İş ID: %s)", j.ID))
			}
			continue
		}

		// A halted job (WP1) stays PENDING with its finished files recorded
		// COMPLETED: read them BEFORE the old record is deleted so the resumed
		// run skips them. If they cannot be read, do not resume this job:
		// redoing completed files would duplicate them (keep_both) or rewrite
		// them (overwrite).
		completed, cErr := qdb.GetCompletedItemPaths(j.ID)
		if cErr != nil {
			if m.logger != nil {
				m.logger("ERROR", fmt.Sprintf("NCommander: Kurtarılan işin tamamlanan dosyaları okunamadı, iş yeniden başlatılmadı (İş ID: %s): %v", j.ID, cErr))
			}
			continue
		}

		// Delete old record so StartTransfer creates a clean new record
		_ = qdb.DeleteJob(j.ID)

		op := OpCopy
		if strings.EqualFold(j.OpType, string(OpMove)) {
			op = OpMove
		}

		conflict := ConflictAction(j.ConflictPolicy)
		if conflict == "" {
			conflict = ConflictSmartSkip
		}

		itemsPayload := make([]string, len(details))
		for idx, d := range details {
			b, _ := json.Marshal(d)
			itemsPayload[idx] = string(b)
		}

		// The job record has no worker count / speed limit (adding them is a
		// queue.db schema change, planned in WP4): keep the 4 workers default.
		err = m.startTransferSkipping(ctx, op, j.SrcKind, itemsPayload, j.TgtKind, j.TargetDir, conflict, 4, 0, completed)
		if err != nil {
			if m.logger != nil {
				m.logger("ERROR", fmt.Sprintf("NCommander: Kurtarılan iş başlatılamadı (İş ID: %s): %v", j.ID, err))
			}
		}
	}
	return nil
}

func (m *Manager) GetTransferStatus() TransferStatusSummary {
	return m.transferEngine.GetStatus()
}

func (m *Manager) GetQueuedJobCount() int {
	if m.transferEngine != nil {
		return m.transferEngine.GetQueuedJobCount()
	}
	return 0
}

// SetCleanupEmptyCreatedDirs turns the WP7 orphan target folder cleanup on
// or off (config "cleanup_empty_created_dirs", default on).
func (m *Manager) SetCleanupEmptyCreatedDirs(enabled bool) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetCleanupEmptyCreatedDirs(enabled)
}

// SetMaxSpeedMBps dynamically updates the transfer rate limiter (0 = unlimited)
func (m *Manager) SetMaxSpeedMBps(maxSpeedMBps int) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetMaxSpeedMBps(maxSpeedMBps)
}

// SetRateLimiter sets the shared rate limiter across the manager's transfer engine
func (m *Manager) SetRateLimiter(limiter *gdrive.RateLimiter) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetRateLimiter(limiter)
}

func (m *Manager) Delete(ctx context.Context, sourceKind string, itemPaths []string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	for _, p := range itemPaths {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if m.logger != nil {
			m.logger("INFO", fmt.Sprintf("NCommander: 🗑️ Silme başladı -> '%s' (%s)", p, sourceKind))
		}

		if err := src.Delete(ctx, p); err != nil {
			if m.logger != nil {
				m.logger("ERROR", fmt.Sprintf("NCommander: ❌ Silinemedi ('%s'): %v", p, err))
			}
			return err
		}

		if m.logger != nil {
			m.logger("INFO", fmt.Sprintf("NCommander: ✅ Silme tamamlandı -> '%s'", p))
		}
	}
	return nil
}

// MergeDuplicateFolders merges duplicate folders in a directory or selected items into the oldest folder
func (m *Manager) MergeDuplicateFolders(ctx context.Context, sourceKind string, currentPath string, selectedPaths []string) (*MergeFoldersResult, error) {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return m.transferEngine.MergeDuplicateFolders(ctx, src, currentPath, selectedPaths)
}

// DeduplicateFiles deduplicates files in a directory or selected items
func (m *Manager) DeduplicateFiles(ctx context.Context, sourceKind string, currentPath string, selectedPaths []string) (*DeduplicateFilesResult, error) {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return m.transferEngine.DeduplicateFilesInDirectory(ctx, src, currentPath, selectedPaths)
}

func (m *Manager) CreateFolder(ctx context.Context, sourceKind string, parentPath string, name string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	full := filepath.Join(parentPath, name)
	if sourceKind != string(SourceLocal) {
		full = path.Join(normalizeVirtualPath(parentPath), name)
	}

	if m.logger != nil {
		m.logger("INFO", fmt.Sprintf("NCommander: Klasör oluşturuluyor -> '%s' (%s)", full, sourceKind))
	}

	err = src.CreateDirectory(ctx, full)
	if err != nil {
		if m.logger != nil {
			m.logger("ERROR", fmt.Sprintf("NCommander: Klasör oluşturulamadı ('%s'): %v", full, err))
		}
		return err
	}

	if m.logger != nil {
		m.logger("INFO", fmt.Sprintf("NCommander: Klasör başarıyla oluşturuldu -> '%s'", full))
	}
	return nil
}

func (m *Manager) Rename(ctx context.Context, sourceKind string, oldPath string, newName string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return fmt.Errorf("yeni isim boş olamaz")
	}

	if m.logger != nil {
		m.logger("INFO", fmt.Sprintf("NCommander: İsim değiştiriliyor -> '%s' ➔ '%s' (%s)", oldPath, trimmedName, sourceKind))
	}

	err = src.Rename(ctx, oldPath, trimmedName)
	if err != nil {
		if m.logger != nil {
			m.logger("ERROR", fmt.Sprintf("NCommander: İsim değiştirilemedi ('%s'): %v", oldPath, err))
		}
		return err
	}

	if m.logger != nil {
		m.logger("INFO", fmt.Sprintf("NCommander: İsim başarıyla değiştirildi -> '%s' ➔ '%s'", oldPath, trimmedName))
	}
	return nil
}

func (m *Manager) GetContent(ctx context.Context, sourceKind string, itemPath string) (string, error) {
	if sourceKind == string(SourceLocal) && IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
		archiveFile, innerPath := SplitArchivePath(itemPath)
		var buf bytes.Buffer
		err := ExtractArchiveFile(archiveFile, innerPath, &buf)
		if err != nil {
			return "", err
		}
		return buf.String(), nil
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return "", err
	}
	return src.GetContent(ctx, itemPath)
}

func (m *Manager) GetPreview(ctx context.Context, sourceKind string, itemPath string) (*FilePreview, error) {
	if sourceKind == string(SourceLocal) {
		if IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
			archiveFile, innerPath := SplitArchivePath(itemPath)
			var buf bytes.Buffer
			err := ExtractArchiveFile(archiveFile, innerPath, &buf)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(innerPath)
			ext := strings.ToLower(filepath.Ext(name))
			size := int64(buf.Len())

			if mimeType, isImg := imageExtensions[ext]; isImg {
				return &FilePreview{
					Type:     "image",
					Name:     name,
					Size:     size,
					MimeType: mimeType,
					Content:  base64.StdEncoding.EncodeToString(buf.Bytes()),
					Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
				}, nil
			}

			return &FilePreview{
				Type:     "text",
				Name:     name,
				Size:     size,
				MimeType: "text/plain",
				Content:  buf.String(),
				Info:     fmt.Sprintf("Arşiv Dosyası (%s)", FormatSizeDisplay(size, false)),
			}, nil
		}
		return GenerateLocalFilePreview(ctx, itemPath)
	}

	if sourceKind == string(SourceGDrive) {
		return m.gdriveSource.GeneratePreview(ctx, itemPath)
	}

	// Remote FTP/SFTP file preview
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	err = src.Download(ctx, itemPath, &buf, nil)
	if err != nil {
		return nil, err
	}

	name := path.Base(itemPath)
	ext := strings.ToLower(path.Ext(name))
	size := int64(buf.Len())

	if mimeType, isImg := imageExtensions[ext]; isImg {
		return &FilePreview{
			Type:     "image",
			Name:     name,
			Size:     size,
			MimeType: mimeType,
			Content:  base64.StdEncoding.EncodeToString(buf.Bytes()),
			Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
		}, nil
	}

	return &FilePreview{
		Type:     "text",
		Name:     name,
		Size:     size,
		MimeType: "text/plain",
		Content:  buf.String(),
		Info:     fmt.Sprintf("Uzak Dosya (%s)", FormatSizeDisplay(size, false)),
	}, nil
}

func (m *Manager) SaveContent(ctx context.Context, sourceKind string, itemPath string, content string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}
	return src.SaveContent(ctx, itemPath, content)
}

func (m *Manager) OpenFile(ctx context.Context, sourceKind string, itemPath string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}
	return src.OpenDefault(ctx, itemPath)
}
