package gmail

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
)

type GmailAttachmentConfig struct {
	TargetDriveFolderID   string `json:"target_drive_folder_id"`
	TargetDriveFolderName string `json:"target_drive_folder_name"`
	GroupingType          string `json:"grouping_type"` // "subject_grouped" or "date_grouped"
	AllowedExtensions     string `json:"allowed_extensions"`
	StartDate             string `json:"start_date"` // YYYY-MM-DD
	EndDate               string `json:"end_date"`   // YYYY-MM-DD
	NDaysBefore           int    `json:"n_days_before"`
	EmailFilter           string `json:"email_filter"`
	ProcessLabelName      string `json:"process_label_name"`
	SaveBodyAsImage       bool   `json:"save_body_as_image"`
}

type GmailFinishEvent struct {
	ProcessedMails int64 `json:"processed_mails"`
	TotalMails     int64 `json:"total_mails"`
	SavedFiles     int64 `json:"saved_files"`
	Stopped        bool  `json:"stopped"`
}

type GmailAttachmentEngine struct {
	gmailSrv       *gmail.Service
	driveSrv       *drive.Service
	mu             sync.Mutex
	createFolderMu sync.Mutex
	imageRenderMu  sync.Mutex
	minLocalCutoff time.Time
	isRunning      atomic.Bool
	isPaused       atomic.Bool
	stopRequested  atomic.Bool
	processedCount atomic.Int64
	totalMails     atomic.Int64
	savedFiles     atomic.Int64
	folderCache    sync.Map // key: "parentID::folderName" -> folderID string
	processedMsgMap sync.Map // key: msgID -> bool

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})
}

func NewGmailAttachmentEngine(gmailSrv *gmail.Service, driveSrv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *GmailAttachmentEngine {
	return &GmailAttachmentEngine{
		gmailSrv:     gmailSrv,
		driveSrv:     driveSrv,
		Logger:       logger,
		EventEmitter: eventEmitter,
	}
}

func (e *GmailAttachmentEngine) UpdateServices(gmailSrv *gmail.Service, driveSrv *drive.Service) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gmailSrv = gmailSrv
	e.driveSrv = driveSrv
}

func (e *GmailAttachmentEngine) IsRunning() bool {
	return e.isRunning.Load()
}

func (e *GmailAttachmentEngine) IsPaused() bool {
	return e.isPaused.Load()
}

func (e *GmailAttachmentEngine) Pause() {
	if e.isRunning.Load() {
		e.isPaused.Store(true)
		e.log("INFO", i18n.T("log_attachments_001", "Gmail ek kaydetme işlemi duraklatıldı."))
	}
}

func (e *GmailAttachmentEngine) Resume() {
	if e.isRunning.Load() {
		e.isPaused.Store(false)
		e.log("INFO", i18n.T("log_attachments_002", "Gmail ek kaydetme işlemi devam ettiriliyor."))
	}
}

func (e *GmailAttachmentEngine) Stop() {
	if e.isRunning.Load() {
		e.stopRequested.Store(true)
		e.isPaused.Store(false)
		e.log("INFO", i18n.T("log_attachments_003", "Gmail ek kaydetme durdurma isteği gönderildi..."))
	}
}

func (e *GmailAttachmentEngine) checkPauseAndStop() bool {
	for e.isPaused.Load() && !e.stopRequested.Load() {
		time.Sleep(100 * time.Millisecond)
	}
	return e.stopRequested.Load()
}

func (e *GmailAttachmentEngine) log(level string, msg string) {
	if e.Logger != nil {
		e.Logger(level, msg)
	}
}

func (e *GmailAttachmentEngine) emit(event string, data interface{}) {
	if e.EventEmitter != nil {
		e.EventEmitter(event, data)
	}
}

type messageTask struct {
	Index int
	ID    string
}

func (e *GmailAttachmentEngine) StartSaveAttachments(ctx context.Context, cfg GmailAttachmentConfig) {
	if e.isRunning.Swap(true) {
		e.log("WARNING", i18n.T("log_attachments_004", "Gmail ek kaydetme işlemi zaten çalışıyor."))
		return
	}

	e.isPaused.Store(false)
	e.stopRequested.Store(false)
	e.processedCount.Store(0)
	e.totalMails.Store(0)
	e.savedFiles.Store(0)
	e.folderCache = sync.Map{}

	go func() {
		defer func() {
			e.isRunning.Store(false)
			e.isPaused.Store(false)
			e.emit("gmail:finished", GmailFinishEvent{
				ProcessedMails: e.processedCount.Load(),
				TotalMails:     e.totalMails.Load(),
				SavedFiles:     e.savedFiles.Load(),
				Stopped:        e.stopRequested.Load(),
			})
		}()

		if e.gmailSrv == nil || e.driveSrv == nil {
			e.log("ERROR", i18n.T("log_attachments_005", "Gmail veya Google Drive servisi başlatılamadı. Lütfen kimlik doğrulamasını kontrol edin."))
			return
		}

		// 1. Resolve Target Drive Folder ID
		targetRootID := cfg.TargetDriveFolderID
		if targetRootID == "" || targetRootID == "root" {
			targetFolderName := cfg.TargetDriveFolderName
			if targetFolderName == "" {
				targetFolderName = "Gelen Maillerim"
			}
			folderID, err := e.getOrCreateDriveFolder(e.driveSrv, targetFolderName, "root")
			if err != nil {
				e.log("ERROR", i18n.Tf("log_attachments_006", "Hedef Drive ana klasörü '%s' oluşturulamadı: %v", targetFolderName, err))
				return
			}
			targetRootID = folderID
		}

		// 2. Resolve Grouping Base Folder
		var groupingBaseID string
		var err error
		if cfg.GroupingType == "date_grouped" {
			groupingBaseID, err = e.getOrCreateDriveFolder(e.driveSrv, "Tarihe Göre", targetRootID)
		} else {
			groupingBaseID, err = e.getOrCreateDriveFolder(e.driveSrv, "Konu Başlığına Göre", targetRootID)
		}
		if err != nil {
			e.log("ERROR", i18n.Tf("log_attachments_007", "Gruplama klasörü oluşturulamadı: %v", err))
			return
		}

		// 3. Resolve Process Label in Gmail
		var labelID string
		if cfg.ProcessLabelName != "" {
			labelID, err = e.getOrCreateGmailLabel(cfg.ProcessLabelName)
			if err != nil {
				e.log("WARNING", i18n.Tf("log_attachments_008", "Gmail etiketi '%s' alınamadı/oluşturulamadı: %v", cfg.ProcessLabelName, err))
			} else {
				e.log("INFO", i18n.Tf("log_attachments_009", "Gmail işlem etiketi hazır: '%s'", cfg.ProcessLabelName))
			}
		}

		// 4. Parse Dates & Build Search Query
		queryParts := []string{"has:attachment"}

		// Exclude already labeled messages at server level for maximum search speed
		if cfg.ProcessLabelName != "" && labelID != "" {
			cleanLabel := strings.ReplaceAll(cfg.ProcessLabelName, " ", "-")
			queryParts = append(queryParts, fmt.Sprintf("-label:%s", cleanLabel))
		}

		e.minLocalCutoff = time.Time{}
		if cfg.StartDate != "" {
			if t, err := time.ParseInLocation("2006-01-02", cfg.StartDate, time.Local); err == nil {
				e.minLocalCutoff = t
				queryParts = append(queryParts, fmt.Sprintf("after:%s", t.AddDate(0, 0, -1).Format("2006/01/02")))
			}
		} else if cfg.NDaysBefore > 0 {
			now := time.Now()
			todayMidnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			e.minLocalCutoff = todayMidnight.AddDate(0, 0, -(cfg.NDaysBefore - 1))
			queryDate := e.minLocalCutoff.AddDate(0, 0, -1)
			queryParts = append(queryParts, fmt.Sprintf("after:%s", queryDate.Format("2006/01/02")))
		}

		if cfg.EndDate != "" {
			if t, err := time.Parse("2006-01-02", cfg.EndDate); err == nil {
				nextDay := t.AddDate(0, 0, 1)
				queryParts = append(queryParts, fmt.Sprintf("before:%s", nextDay.Format("2006/01/02")))
			}
		}

		if cfg.EmailFilter != "" {
			emails := splitAndTrim(cfg.EmailFilter, ";,")
			var fromList []string
			for _, em := range emails {
				cleanEm := strings.ReplaceAll(em, "\"", "")
				cleanEm = strings.ReplaceAll(cleanEm, "\r", "")
				cleanEm = strings.ReplaceAll(cleanEm, "\n", "")
				cleanEm = strings.TrimSpace(cleanEm)
				if cleanEm != "" {
					fromList = append(fromList, fmt.Sprintf("from:\"%s\"", cleanEm))
				}
			}
			if len(fromList) > 0 {
				queryParts = append(queryParts, fmt.Sprintf("(%s)", strings.Join(fromList, " OR ")))
			}
		}

		gmailQuery := strings.Join(queryParts, " ")
		e.log("INFO", i18n.Tf("log_attachments_010", "Gmail arama sorgusu çalıştırılıyor: '%s'", gmailQuery))

		// 5. Allowed extensions map
		allowedExtMap := make(map[string]bool)
		extList := splitAndTrim(cfg.AllowedExtensions, ";, ")
		for _, ext := range extList {
			cleanExt := strings.ToLower(strings.TrimPrefix(ext, "."))
			if cleanExt != "" {
				allowedExtMap[cleanExt] = true
			}
		}
		if len(allowedExtMap) > 0 {
			e.log("INFO", i18n.Tf("log_attachments_011", "İzin verilen dosya uzantıları: %s", strings.Join(extList, ", ")))
		}

		// 6. Fetch matching message IDs
		var messageIDs []string
		pageToken := ""
		for {
			if e.checkPauseAndStop() {
				e.log("WARNING", i18n.T("log_attachments_012", "İşlem kullanıcı tarafından durduruldu."))
				return
			}

			call := e.gmailSrv.Users.Messages.List("me").Q(gmailQuery).PageToken(pageToken).MaxResults(100)
			resp, err := call.Do()
			if err != nil {
				if isScopeError(err) {
					e.log("ERROR", i18n.T("log_attachments_013", "❌ Google Yetkilendirme Hatası: Mevcut OAuth oturumunuzda Gmail erişim izinleri eksik!"))
					e.log("WARNING", i18n.T("log_attachments_014", "⚠️ Gmail izni eksik; hesabı Hesaplar bölümünden yeniden bağlayıp (aynı e-posta ile 'Hesap Ekle') tarayıcıda Gmail izinlerini verin. Mevcut oturum (token) silinmedi."))
				} else {
					e.log("ERROR", i18n.Tf("log_attachments_015", "Gmail mesaj listeleme hatası: %v", err))
				}
				break
			}

			for _, m := range resp.Messages {
				messageIDs = append(messageIDs, m.Id)
			}

			pageToken = resp.NextPageToken
			if pageToken == "" {
				break
			}
		}

		totalCount := int64(len(messageIDs))
		e.totalMails.Store(totalCount)
		e.log("INFO", i18n.Tf("log_attachments_016", "Toplam %d adet ek içeren işlenecek e-posta bulundu. Paralel motor ile işleme başlanıyor...", totalCount))

		e.emit("gmail:start", map[string]interface{}{
			"total_mails": totalCount,
		})

		if totalCount == 0 {
			e.log("INFO", i18n.T("log_attachments_017", "Belirtilen filtrelere uyan işlenecek yeni e-posta bulunamadı."))
			return
		}

		// 7. Concurrent Worker Pool Processing (Dynamically scaled between 2 and 16 based on CPU cores)
		numWorkers := runtime.NumCPU()
		if numWorkers < 2 {
			numWorkers = 2
		} else if numWorkers > 16 {
			numWorkers = 16
		}
		if int(totalCount) < numWorkers {
			numWorkers = int(totalCount)
		}

		taskChan := make(chan messageTask, totalCount)
		for idx, msgID := range messageIDs {
			taskChan <- messageTask{Index: idx + 1, ID: msgID}
		}
		close(taskChan)

		var wg sync.WaitGroup
		for w := 1; w <= numWorkers; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				for task := range taskChan {
					if e.checkPauseAndStop() {
						return
					}
					e.processSingleMessage(ctx, workerID, task.Index, totalCount, task.ID, cfg, groupingBaseID, labelID, allowedExtMap)
				}
			}(w)
		}

		wg.Wait()

		e.log("INFO", i18n.Tf("log_attachments_018", "Gmail ek kaydetme işlemi tamamlandı. Toplam %d e-posta işlendi, %d adet ek Drive'a başarıyla kaydedildi.",
			e.processedCount.Load(), e.savedFiles.Load()))
	}()
}

func (e *GmailAttachmentEngine) processSingleMessage(
	ctx context.Context,
	workerID int,
	idx int,
	totalCount int64,
	msgID string,
	cfg GmailAttachmentConfig,
	groupingBaseID string,
	labelID string,
	allowedExtMap map[string]bool,
) {
	// Selective fields request for maximum speed & minimal memory footprint
	msg, err := e.gmailSrv.Users.Messages.Get("me", msgID).
		Format("full").
		Fields("id,threadId,internalDate,labelIds,payload(headers,parts,filename,body)").
		Do()

	if err != nil {
		e.log("ERROR", i18n.Tf("log_attachments_019", "[Worker #%d] [%d/%d] E-posta (%s) detayları alınamadı: %v", workerID, idx, totalCount, msgID, err))
		e.processedCount.Add(1)
		return
	}

	// Double-check if already labeled
	if labelID != "" {
		for _, lbl := range msg.LabelIds {
			if lbl == labelID {
				subjectHeader := extractHeader(msg.Payload.Headers, "Subject")
				e.log("INFO", i18n.Tf("log_attachments_020", "[Worker #%d] [%d/%d] Zaten işlenmiş (Etiketli), atlandı -> '%s'", workerID, idx, totalCount, truncate(subjectHeader, 45)))
				e.processedCount.Add(1)
				e.emitProgress(subjectHeader)
				return
			}
		}
	}

	subject := extractHeader(msg.Payload.Headers, "Subject")
	if subject == "" {
		subject = "Konusuz E-Posta"
	}
	fromSender := extractHeader(msg.Payload.Headers, "From")
	dateStr := extractHeader(msg.Payload.Headers, "Date")

	msgDate := time.Now()
	if dateStr != "" {
		if parsedDate, pErr := mail.ParseDate(dateStr); pErr == nil {
			msgDate = parsedDate
		}
	} else if msg.InternalDate > 0 {
		msgDate = time.UnixMilli(msg.InternalDate)
	}

	if !e.minLocalCutoff.IsZero() && msgDate.Before(e.minLocalCutoff) {
		e.log("INFO", i18n.Tf("log_attachments_021", "[Worker #%d] [%d/%d] Tarih sınırı öncesinde kaldığı için atlandı (%s) -> '%s'", workerID, idx, totalCount, msgDate.Format("2006-01-02 15:04"), truncate(subject, 40)))
		e.processedCount.Add(1)
		e.emitProgress(subject)
		return
	}

	e.log("INFO", i18n.Tf("log_attachments_022", "[Worker #%d] [%d/%d] E-Posta İşleniyor -> '%s' (Gönderen: %s, Tarih: %s)", workerID, idx, totalCount, truncate(subject, 40), truncate(fromSender, 30), msgDate.Format("2006-01-02")))

	// Determine Target Subfolder in Google Drive (Uses 0ms In-Memory Cache)
	cleanSubj := sanitizeFolderName(subject)

	var mailTargetFolderID string
	if cfg.GroupingType == "date_grouped" {
		dateFolderName := msgDate.Format("2006-01-02")
		dateFolderID, dfErr := e.getOrCreateDriveFolder(e.driveSrv, dateFolderName, groupingBaseID)
		if dfErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_023", "Tarih klasörü (%s) oluşturulamadı: %v", dateFolderName, dfErr))
			e.processedCount.Add(1)
			return
		}
		subFolderID, sfErr := e.getOrCreateDriveFolder(e.driveSrv, cleanSubj, dateFolderID)
		if sfErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_024", "Konu klasörü (%s) oluşturulamadı: %v", cleanSubj, sfErr))
			e.processedCount.Add(1)
			return
		}
		mailTargetFolderID = subFolderID
	} else {
		subFolderID, sfErr := e.getOrCreateSubjectFolder(e.driveSrv, cleanSubj, msgDate, groupingBaseID)
		if sfErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_024", "Konu klasörü (%s) oluşturulamadı: %v", cleanSubj, sfErr))
			e.processedCount.Add(1)
			return
		}
		mailTargetFolderID = subFolderID
	}

	// Expand full thread to capture ALL replies (including text-only replies without attachments)
	if msg.ThreadId != "" {
		thread, tErr := e.gmailSrv.Users.Threads.Get("me", msg.ThreadId).
			Format("full").
			Do()

		if tErr != nil {
			e.log("WARNING", i18n.Tf("log_attachments_025", "[Worker #%d] Konuşma zinciri (%s) alınamadı: %v", workerID, msg.ThreadId, tErr))
		} else if thread != nil && len(thread.Messages) > 0 {
			for _, m := range thread.Messages {
				if m == nil {
					continue
				}
				if _, loaded := e.processedMsgMap.LoadOrStore(m.Id, true); loaded {
					continue
				}
				alreadyLabeled := false
				if labelID != "" {
					for _, lbl := range m.LabelIds {
						if lbl == labelID {
							alreadyLabeled = true
							break
						}
					}
				}
				if alreadyLabeled {
					continue
				}
				e.processMessageData(ctx, m, workerID, idx, totalCount, cfg, mailTargetFolderID, labelID, allowedExtMap)
			}
			e.processedCount.Add(1)
			return
		}
	}

	e.processMessageData(ctx, msg, workerID, idx, totalCount, cfg, mailTargetFolderID, labelID, allowedExtMap)
	e.processedCount.Add(1)
}

func (e *GmailAttachmentEngine) downloadAttachmentData(msgID string, attachmentID string) ([]byte, error) {
	attData, attErr := e.gmailSrv.Users.Messages.Attachments.Get("me", msgID, attachmentID).Do()
	if attErr != nil {
		return nil, attErr
	}
	rawBytes, decErr := base64.URLEncoding.DecodeString(attData.Data)
	if decErr != nil {
		rawBytes, decErr = base64.StdEncoding.DecodeString(attData.Data)
	}
	if decErr != nil {
		return nil, decErr
	}
	return rawBytes, nil
}

func (e *GmailAttachmentEngine) processMessageData(
	ctx context.Context,
	m *gmail.Message,
	workerID int,
	idx int,
	totalCount int64,
	cfg GmailAttachmentConfig,
	mailTargetFolderID string,
	labelID string,
	allowedExtMap map[string]bool,
) {
	if m == nil || m.Payload == nil {
		return
	}

	subject := extractHeader(m.Payload.Headers, "Subject")
	if subject == "" {
		subject = "Konusuz E-Posta"
	}
	fromSender := extractHeader(m.Payload.Headers, "From")
	dateStr := extractHeader(m.Payload.Headers, "Date")

	mDate := time.Now()
	if dateStr != "" {
		if parsedDate, pErr := mail.ParseDate(dateStr); pErr == nil {
			mDate = parsedDate
		}
	} else if m.InternalDate > 0 {
		mDate = time.UnixMilli(m.InternalDate)
	}

	if !e.minLocalCutoff.IsZero() && mDate.Before(e.minLocalCutoff) {
		return
	}

	// 1. Extract & Download Attachments
	attachments := e.extractAttachmentsFromPayload(m.Payload)
	savedAny := false

	for _, att := range attachments {
		if e.checkPauseAndStop() {
			break
		}

		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(att.Filename), "."))
		if len(allowedExtMap) > 0 && !allowedExtMap[ext] {
			e.log("DEBUG", i18n.Tf("log_attachments_026", "[Worker #%d] Ek uzantısı izin verilmeyenler listesinde, atlandı: '%s'", workerID, att.Filename))
			continue
		}

		rawBytes, attErr := e.downloadAttachmentData(m.Id, att.AttachmentID)
		if attErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_027", "[Worker #%d] Ek verisi indirilemedi ('%s'): %v", workerID, att.Filename, attErr))
			continue
		}

		upErr := e.uploadAttachmentToDrive(att.Filename, rawBytes, att.MimeType, mailTargetFolderID)
		if upErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_028", "[Worker #%d] Ek Drive'a yüklenemedi ('%s'): %v", workerID, att.Filename, upErr))
		} else {
			savedAny = true
			e.savedFiles.Add(1)
			e.log("INFO", i18n.Tf("log_attachments_029", "[Worker #%d]  ↳ 📎 Ek Drive'a Kaydedildi: '%s' (%d bytes)", workerID, att.Filename, len(rawBytes)))
		}
	}

	// 2. Save Email Body as PNG (if enabled)
	if cfg.SaveBodyAsImage {
		htmlBody, plainTextBody := extractEmailBody(m.Payload)
		pngBytes, renderErr := e.renderEmailToPNG(ctx, mDate, fromSender, subject, htmlBody, plainTextBody)
		if renderErr != nil {
			e.log("ERROR", i18n.Tf("log_attachments_030", "[Worker #%d] E-posta içeriği resme dönüştürülemedi: %v", workerID, renderErr))
		} else {
			dateHourStr := mDate.Format("2006-01-02 15:04")
			senderName := extractSenderName(fromSender)
			cleanSender := sanitizeFolderName(senderName)
			pngFilename := fmt.Sprintf("[%s] E-Posta İçeriği - %s.png", dateHourStr, cleanSender)

			upErr := e.uploadAttachmentToDrive(pngFilename, pngBytes, "image/png", mailTargetFolderID)
			if upErr != nil {
				e.log("ERROR", i18n.Tf("log_attachments_031", "[Worker #%d] E-posta metin görseli Drive'a yüklenemedi ('%s'): %v", workerID, pngFilename, upErr))
			} else {
				savedAny = true
				e.savedFiles.Add(1)
				e.log("INFO", i18n.Tf("log_attachments_032", "[Worker #%d]  ↳ 🖼️ E-Posta Metin Görseli Drive'a Kaydedildi: '%s'", workerID, pngFilename))
			}
		}
	}

	// 3. Mark message as labeled
	if labelID != "" {
		err := e.addLabelToMessage(m.Id, labelID)
		if err != nil {
			e.log("ERROR", i18n.Tf("log_attachments_033", "[Worker #%d] E-postaya etiket eklenemedi: %v", workerID, err))
		} else {
			e.log("DEBUG", i18n.Tf("log_attachments_034", "[Worker #%d] E-posta 'Ekler Kaydedildi' etiketiyle işaretlendi.", workerID))
		}
	}

	if savedAny {
		e.emitProgress(subject)
	}
}

func (e *GmailAttachmentEngine) addLabelToMessage(msgID string, labelID string) error {
	if labelID == "" {
		return nil
	}
	_, err := e.gmailSrv.Users.Messages.Modify("me", msgID, &gmail.ModifyMessageRequest{
		AddLabelIds: []string{labelID},
	}).Do()
	return err
}

func extractSenderName(fromHeader string) string {
	if fromHeader == "" {
		return "Bilinmeyen Gönderen"
	}
	if parsed, err := mail.ParseAddress(fromHeader); err == nil && parsed.Name != "" {
		return parsed.Name
	}
	if idx := strings.Index(fromHeader, "<"); idx > 0 {
		return strings.TrimSpace(fromHeader[:idx])
	}
	return fromHeader
}

func extractEmailBody(part *gmail.MessagePart) (string, string) {
	if part == nil {
		return "", ""
	}
	var htmlBody, textBody string

	var decodeBody = func(b *gmail.MessagePartBody) string {
		if b == nil || b.Data == "" {
			return ""
		}
		rawBytes, err := base64.URLEncoding.DecodeString(b.Data)
		if err != nil {
			rawBytes, err = base64.StdEncoding.DecodeString(b.Data)
		}
		if err != nil {
			return ""
		}
		return string(rawBytes)
	}

	if part.MimeType == "text/html" {
		htmlBody = decodeBody(part.Body)
	} else if part.MimeType == "text/plain" {
		textBody = decodeBody(part.Body)
	}

	for _, p := range part.Parts {
		subHtml, subText := extractEmailBody(p)
		if subHtml != "" && htmlBody == "" {
			htmlBody = subHtml
		}
		if subText != "" && textBody == "" {
			textBody = subText
		}
	}

	return htmlBody, textBody
}

var (
	cachedBrowserPath string
	browserPathOnce   sync.Once
)

func getHeadlessBrowserPath() string {
	browserPathOnce.Do(func() {
		// 1. Try finding browser in system PATH first
		pathLookups := []string{
			"google-chrome",
			"google-chrome-stable",
			"chromium",
			"chromium-browser",
			"microsoft-edge",
			"microsoft-edge-stable",
			"brave-browser",
			"msedge",
			"chrome",
		}
		for _, binName := range pathLookups {
			if path, err := exec.LookPath(binName); err == nil && path != "" {
				cachedBrowserPath = path
				return
			}
		}

		// 2. Specific OS directory candidates
		candidates := []string{
			// Windows
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files\BraveSoftware\Brave-Browser\Application\brave.exe`,
			`C:\Program Files (x86)\BraveSoftware\Brave-Browser\Application\brave.exe`,
			// Linux / Linux Mint / Ubuntu
			"/usr/bin/google-chrome",
			"/usr/bin/google-chrome-stable",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
			"/usr/bin/microsoft-edge",
			"/usr/bin/microsoft-edge-stable",
			"/usr/bin/brave-browser",
			"/snap/bin/chromium",
			"/var/lib/flatpak/exports/bin/com.google.Chrome",
			// macOS
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
		for _, path := range candidates {
			if _, err := os.Stat(path); err == nil {
				cachedBrowserPath = path
				return
			}
		}
	})
	return cachedBrowserPath
}

func (e *GmailAttachmentEngine) renderEmailToPNG(ctx context.Context, msgDate time.Time, sender string, subject string, htmlBody string, plainTextBody string) ([]byte, error) {
	e.imageRenderMu.Lock()
	defer e.imageRenderMu.Unlock()

	browserPath := getHeadlessBrowserPath()
	if browserPath == "" {
		return generateFallbackEmailImage(msgDate, sender, subject, plainTextBody)
	}

	tempDir := os.TempDir()
	htmlFile, err := os.CreateTemp(tempDir, "gmail_body_*.html")
	if err != nil {
		return generateFallbackEmailImage(msgDate, sender, subject, plainTextBody)
	}
	htmlPath := htmlFile.Name()
	defer os.Remove(htmlPath)

	pngPath := htmlPath + ".png"
	defer os.Remove(pngPath)

	profileDir, _ := os.MkdirTemp(tempDir, "edge_prof_*")
	if profileDir != "" {
		defer os.RemoveAll(profileDir)
	}

	bodyHTML := htmlBody
	if bodyHTML == "" {
		escaped := html.EscapeString(plainTextBody)
		bodyHTML = "<p style='white-space: pre-wrap;'>" + strings.ReplaceAll(escaped, "\n", "<br/>") + "</p>"
	}

	senderName := extractSenderName(sender)
	avatarInitial := "M"
	if len(senderName) > 0 {
		avatarInitial = strings.ToUpper(string([]rune(senderName)[0]))
	}

	dateFormatted := msgDate.Format("2006-01-02 15:04")

	templateHTML := `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data: http: https:; style-src 'unsafe-inline';">
<style>
  body { font-family: 'Segoe UI', Tahoma, Geneva, Verdana, sans-serif; background: #f8f9fa; margin: 0; padding: 20px; color: #202124; }
  .email-card { background: #ffffff; border: 1px solid #dadce0; border-radius: 8px; padding: 24px; max-width: 860px; box-shadow: 0 1px 3px rgba(0,0,0,0.1); margin: 0 auto; }
  .subject { font-size: 18px; font-weight: bold; color: #1a73e8; margin-bottom: 16px; word-break: break-word; }
  .header-row { display: flex; align-items: center; margin-bottom: 16px; border-bottom: 1px solid #f1f3f4; padding-bottom: 12px; }
  .avatar { width: 44px; height: 44px; background: #1a73e8; color: #ffffff; font-weight: bold; font-size: 20px; border-radius: 50%; display: flex; align-items: center; justify-content: center; margin-right: 12px; flex-shrink: 0; }
  .meta { flex: 1; }
  .sender { font-weight: bold; font-size: 15px; color: #202124; }
  .date { color: #5f6368; font-size: 13px; margin-top: 3px; }
  .body-content { font-size: 14px; line-height: 1.6; color: #3c4043; word-break: break-word; margin-top: 16px; }
</style>
</head>
<body>
<div class="email-card">
  <div class="subject">{{SUBJECT}}</div>
  <div class="header-row">
    <div class="avatar">{{AVATAR}}</div>
    <div class="meta">
      <div class="sender">{{SENDER}}</div>
      <div class="date">📅 {{DATE}}</div>
    </div>
  </div>
  <div class="body-content">
    {{BODY}}
  </div>
</div>
</body>
</html>`

	fullHTML := strings.ReplaceAll(templateHTML, "{{SUBJECT}}", html.EscapeString(subject))
	fullHTML = strings.ReplaceAll(fullHTML, "{{AVATAR}}", avatarInitial)
	fullHTML = strings.ReplaceAll(fullHTML, "{{SENDER}}", html.EscapeString(sender))
	fullHTML = strings.ReplaceAll(fullHTML, "{{DATE}}", dateFormatted)
	fullHTML = strings.ReplaceAll(fullHTML, "{{BODY}}", bodyHTML)

	if _, wErr := htmlFile.WriteString(fullHTML); wErr != nil {
		htmlFile.Close()
		return generateFallbackEmailImage(msgDate, sender, subject, plainTextBody)
	}
	htmlFile.Close()

	// Convert HTML file path to proper file:/// URI scheme
	fileURI := "file:///" + filepath.ToSlash(htmlPath)

	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-dev-shm-usage",
		"--hide-scrollbars",
		"--screenshot=" + pngPath,
		"--window-size=960,1200",
	}
	if profileDir != "" {
		args = append(args, "--user-data-dir="+profileDir)
	}
	args = append(args, fileURI)

	// Context with 6-second timeout for headless browser execution
	renderCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	cmd := exec.CommandContext(renderCtx, browserPath, args...)
	_ = cmd.Run()

	// Wait up to 2 seconds for file to be generated
	for i := 0; i < 10; i++ {
		if fi, stErr := os.Stat(pngPath); stErr == nil && fi.Size() > 0 {
			pngBytes, readErr := os.ReadFile(pngPath)
			if readErr == nil && len(pngBytes) > 0 {
				return pngBytes, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Pure Go Fallback Image Generator (If Edge is unavailable, timed out or fails)
	return generateFallbackEmailImage(msgDate, sender, subject, plainTextBody)
}

func generateFallbackEmailImage(msgDate time.Time, sender string, subject string, plainTextBody string) ([]byte, error) {
	width, height := 900, 700
	img := image.NewRGBA(image.Rect(0, 0, width, height))

	bgColor := color.RGBA{248, 249, 250, 255}
	cardBg := color.RGBA{255, 255, 255, 255}
	headerBlue := color.RGBA{26, 115, 232, 255}
	textColor := color.RGBA{32, 33, 36, 255}
	subtextColor := color.RGBA{95, 99, 104, 255}

	draw.Draw(img, img.Bounds(), &image.Uniform{bgColor}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(20, 20, width-20, height-20), &image.Uniform{cardBg}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(20, 20, width-20, 55), &image.Uniform{headerBlue}, image.Point{}, draw.Src)

	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(color.RGBA{255, 255, 255, 255}),
		Face: basicfont.Face7x13,
		Dot:  fixed.Point26_6{X: fixed.I(35), Y: fixed.I(42)},
	}
	d.DrawString("GMAIL E-POSTA İÇERİĞİ")

	// Subject Line
	d.Src = image.NewUniform(headerBlue)
	d.Dot = fixed.Point26_6{X: fixed.I(40), Y: fixed.I(85)}
	d.DrawString("Konu: " + truncate(subject, 90))

	// Sender & Date
	d.Src = image.NewUniform(subtextColor)
	d.Dot = fixed.Point26_6{X: fixed.I(40), Y: fixed.I(110)}
	d.DrawString(fmt.Sprintf("Gonderen: %s  |  Tarih: %s", truncate(extractSenderName(sender), 45), msgDate.Format("2006-01-02 15:04")))

	// Divider line
	draw.Draw(img, image.Rect(40, 125, width-40, 126), &image.Uniform{color.RGBA{230, 230, 230, 255}}, image.Point{}, draw.Src)

	// Body text lines
	d.Src = image.NewUniform(textColor)
	lines := wrapText(plainTextBody, 110)
	if len(lines) == 0 {
		lines = []string{"(E-Posta Metin Icerigi Yok)"}
	}

	y := 150
	for idx, line := range lines {
		if y > height-40 {
			d.Dot = fixed.Point26_6{X: fixed.I(40), Y: fixed.I(y)}
			d.DrawString("... [Devami Mail Ekinde veya Gmail Uzerinde]")
			break
		}
		d.Dot = fixed.Point26_6{X: fixed.I(40), Y: fixed.I(y)}
		d.DrawString(line)
		y += 18
		if idx > 25 {
			break
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func wrapText(text string, maxCharsPerLine int) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rawLines := strings.Split(text, "\n")
	var result []string

	for _, l := range rawLines {
		l = strings.TrimSpace(l)
		if l == "" {
			result = append(result, "")
			continue
		}
		for len(l) > maxCharsPerLine {
			result = append(result, l[:maxCharsPerLine])
			l = l[maxCharsPerLine:]
		}
		if len(l) > 0 {
			result = append(result, l)
		}
	}
	return result
}

func (e *GmailAttachmentEngine) emitProgress(currentSubject string) {
	e.emit("gmail:progress", map[string]interface{}{
		"processed_mails": e.processedCount.Load(),
		"total_mails":     e.totalMails.Load(),
		"saved_files":     e.savedFiles.Load(),
		"current_subject": currentSubject,
	})
}

type attachmentInfo struct {
	Filename     string
	AttachmentID string
	MimeType     string
	Size         int64
}

func (e *GmailAttachmentEngine) extractAttachmentsFromPayload(payload *gmail.MessagePart) []attachmentInfo {
	var list []attachmentInfo
	if payload == nil {
		return list
	}

	if payload.Filename != "" && payload.Body != nil && payload.Body.AttachmentId != "" {
		list = append(list, attachmentInfo{
			Filename:     payload.Filename,
			AttachmentID: payload.Body.AttachmentId,
			MimeType:     payload.MimeType,
			Size:         payload.Body.Size,
		})
	}

	for _, part := range payload.Parts {
		list = append(list, e.extractAttachmentsFromPayload(part)...)
	}

	return list
}

func (e *GmailAttachmentEngine) uploadAttachmentToDrive(filename string, data []byte, mimeType string, parentFolderID string) error {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	baseName := strings.TrimSuffix(filename, filepath.Ext(filename))
	ext := filepath.Ext(filename)
	safeName := gdrive.EscapeDriveQueryLiteral(filename)

	// Check existing file in target folder
	q := fmt.Sprintf("name='%s' and '%s' in parents and trashed=false", safeName, parentFolderID)
	listRes, err := e.driveSrv.Files.List().Q(q).Fields("files(id, name, size)").PageSize(10).Do()
	if err == nil && len(listRes.Files) > 0 {
		exactMatch := false
		for _, f := range listRes.Files {
			if f.Size == int64(len(data)) {
				exactMatch = true
				break
			}
		}
		if exactMatch {
			e.log("INFO", i18n.Tf("log_attachments_035", "  ↳ '%s' dosyası Drive'da birebir aynı boyutta mevcut, atlandı.", filename))
			return nil
		}

		// Auto-rename if different size exists
		counter := 1
		for {
			candidateName := fmt.Sprintf("%s (%d)%s", baseName, counter, ext)
			safeCand := strings.ReplaceAll(candidateName, "'", "\\'")
			candQ := fmt.Sprintf("name='%s' and '%s' in parents and trashed=false", safeCand, parentFolderID)
			candRes, _ := e.driveSrv.Files.List().Q(candQ).Fields("files(id)").PageSize(1).Do()
			if candRes == nil || len(candRes.Files) == 0 {
				filename = candidateName
				break
			}
			counter++
		}
	}

	// WP6: created with a pre-generated ID (a retry never leaves two copies).
	sum := md5.Sum(data)
	md5Hex := hex.EncodeToString(sum[:])
	_, createErr := gdrive.CreateIdempotent(context.Background(), e.driveSrv, gdrive.CreateSpec{
		Kind:     gdrive.CreateFile,
		ParentID: parentFolderID,
		Name:     filename,
		Size:     int64(len(data)),
		MD5:      func() string { return md5Hex },
		Logger:   e.log,
	}, func(ctx context.Context, id string) (*drive.File, error) {
		fileMeta := &drive.File{
			Id:      id,
			Name:    filename,
			Parents: []string{parentFolderID},
		}
		return e.driveSrv.Files.Create(fileMeta).
			Context(ctx).
			Media(bytes.NewReader(data), googleapi.ContentType(mimeType)).
			Fields("id").
			Do()
	})

	return createErr
}

// createFolderIdempotent (WP6) creates folder name under parentID ("" or
// "root" = My Drive) with a pre-generated ID.
func (e *GmailAttachmentEngine) createFolderIdempotent(srv *drive.Service, name string, parentID string) (string, error) {
	specParent := parentID
	if specParent == "" {
		specParent = "root"
	}
	res, err := gdrive.CreateIdempotent(context.Background(), srv, gdrive.CreateSpec{
		Kind:     gdrive.CreateFolder,
		ParentID: specParent,
		Name:     name,
		MimeType: "application/vnd.google-apps.folder",
		Size:     -1,
		Logger:   e.log,
	}, func(ctx context.Context, id string) (*drive.File, error) {
		fileMeta := &drive.File{
			Id:       id,
			Name:     name,
			MimeType: "application/vnd.google-apps.folder",
		}
		if parentID != "" && parentID != "root" {
			fileMeta.Parents = []string{parentID}
		}
		return srv.Files.Create(fileMeta).Context(ctx).Fields("id").Do()
	})
	if err != nil {
		return "", err
	}
	return res.File.Id, nil
}

// getOrCreateDriveFolder uses an in-memory thread-safe cache for 0ms folder lookups
func (e *GmailAttachmentEngine) getOrCreateDriveFolder(srv *drive.Service, folderName string, parentID string) (string, error) {
	cacheKey := parentID + "::" + folderName
	if val, ok := e.folderCache.Load(cacheKey); ok {
		return val.(string), nil
	}

	e.createFolderMu.Lock()
	defer e.createFolderMu.Unlock()

	// Double check cache after acquiring mutex lock
	if val, ok := e.folderCache.Load(cacheKey); ok {
		return val.(string), nil
	}

	safeName := gdrive.EscapeDriveQueryLiteral(folderName)
	query := fmt.Sprintf("name='%s' and mimeType='application/vnd.google-apps.folder' and trashed=false", safeName)
	if parentID != "" && parentID != "root" {
		query += fmt.Sprintf(" and '%s' in parents", parentID)
	} else {
		query += " and 'root' in parents"
	}

	res, err := srv.Files.List().Q(query).Fields("files(id, name)").PageSize(5).Do()
	if err == nil && len(res.Files) > 0 {
		fID := res.Files[0].Id
		e.folderCache.Store(cacheKey, fID)
		return fID, nil
	}

	createdID, createErr := e.createFolderIdempotent(srv, folderName, parentID)
	if createErr != nil {
		return "", createErr
	}

	e.folderCache.Store(cacheKey, createdID)
	return createdID, nil
}

func (e *GmailAttachmentEngine) getOrCreateSubjectFolder(srv *drive.Service, cleanSubj string, msgDate time.Time, groupingBaseID string) (string, error) {
	cacheKey := groupingBaseID + "::subj::" + cleanSubj
	if val, ok := e.folderCache.Load(cacheKey); ok {
		return val.(string), nil
	}

	e.createFolderMu.Lock()
	defer e.createFolderMu.Unlock()

	// Double check cache after acquiring mutex lock
	if val, ok := e.folderCache.Load(cacheKey); ok {
		return val.(string), nil
	}

	// Search for any existing folder in groupingBaseID whose name ends with cleanSubj or contains cleanSubj
	safeSubj := gdrive.EscapeDriveQueryLiteral(cleanSubj)
	query := fmt.Sprintf("name contains '%s' and mimeType='application/vnd.google-apps.folder' and trashed=false", safeSubj)
	if groupingBaseID != "" && groupingBaseID != "root" {
		query += fmt.Sprintf(" and '%s' in parents", groupingBaseID)
	} else {
		query += " and 'root' in parents"
	}

	res, err := srv.Files.List().Q(query).Fields("files(id, name)").PageSize(10).Do()
	if err == nil && len(res.Files) > 0 {
		// Prefer folder that ends with cleanSubj or equals cleanSubj
		for _, f := range res.Files {
			if strings.HasSuffix(f.Name, cleanSubj) || f.Name == cleanSubj {
				e.folderCache.Store(cacheKey, f.Id)
				return f.Id, nil
			}
		}
		fID := res.Files[0].Id
		e.folderCache.Store(cacheKey, fID)
		return fID, nil
	}

	// No folder exists yet -> create initial folder with message date prefix
	datePrefix := fmt.Sprintf("[%s] ", msgDate.Format("2006-01-02"))
	finalFolderTitle := datePrefix + cleanSubj

	createdID, createErr := e.createFolderIdempotent(srv, finalFolderTitle, groupingBaseID)
	if createErr != nil {
		return "", createErr
	}

	e.folderCache.Store(cacheKey, createdID)
	return createdID, nil
}

func isScopeError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "insufficient") || strings.Contains(msg, "scope") || strings.Contains(msg, "403")
}

func (e *GmailAttachmentEngine) getOrCreateGmailLabel(labelName string) (string, error) {
	res, err := e.gmailSrv.Users.Labels.List("me").Do()
	if err == nil {
		for _, lbl := range res.Labels {
			if strings.EqualFold(lbl.Name, labelName) {
				return lbl.Id, nil
			}
		}
	} else if isScopeError(err) {
		return "", fmt.Errorf("OAuth izinleri yetersiz (Gmail izni eksik); hesabı Hesaplar bölümünden yeniden bağlayıp (aynı e-posta ile 'Hesap Ekle') tarayıcıda Gmail izinlerini verin: %w", err)
	}

	newLabel := &gmail.Label{
		Name:                  labelName,
		LabelListVisibility:   "labelShow",
		MessageListVisibility: "show",
	}

	created, createErr := e.gmailSrv.Users.Labels.Create("me", newLabel).Do()
	if createErr != nil {
		if isScopeError(createErr) {
			return "", fmt.Errorf("OAuth izinleri yetersiz (Gmail izni eksik); hesabı Hesaplar bölümünden yeniden bağlayıp (aynı e-posta ile 'Hesap Ekle') tarayıcıda Gmail izinlerini verin: %w", createErr)
		}
		// WP6: the create was not re-sent after an uncertain failure; the
		// label may exist now. Look it up once instead of failing.
		if errors.Is(createErr, gdrive.ErrOutcomeUnknown) {
			if res, lerr := e.gmailSrv.Users.Labels.List("me").Do(); lerr == nil {
				for _, lbl := range res.Labels {
					if strings.EqualFold(lbl.Name, labelName) {
						return lbl.Id, nil
					}
				}
			}
		}
		return "", createErr
	}
	return created.Id, nil
}

func extractHeader(headers []*gmail.MessagePartHeader, name string) string {
	for _, h := range headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func sanitizeFolderName(name string) string {
	rePrefix := regexp.MustCompile(`(?i)^(re|fwd|fw|ynt|ilt|wd|wg):\s*`)
	clean := rePrefix.ReplaceAllString(name, "")
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return "Konusuz"
	}
	clean = gdrive.SanitizeFileName(clean)
	if clean == "" || clean == "isimsiz" {
		clean = "Konusuz"
	}
	if len(clean) > 80 {
		clean = strings.TrimRight(clean[:80], ". ")
	}
	return clean
}

func splitAndTrim(s string, seps string) []string {
	f := func(c rune) bool {
		return strings.ContainsRune(seps, c)
	}
	raw := strings.FieldsFunc(s, f)
	var out []string
	for _, r := range raw {
		trimmed := strings.TrimSpace(r)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
