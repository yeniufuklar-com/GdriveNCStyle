package main

// Görev 8: ortak fark listesi (DiffSet) için Wails bağlamaları. İnce
// sarmalayıcılardır; kurallar pkg/ncommander/diff_store.go ve diff_jobs.go'da.

import (
	"fmt"

	"gdrive_mirror_wails/pkg/ncommander"
)

var errNCNotStarted = fmt.Errorf("NCommander başlatılamadı")

// NCDiffCompare iki kökü alt klasörleriyle karşılaştırır ve sonucu tek etkin
// fark listesi olarak saklar (tarama ilerlemesi: nc:diff_progress).
func (a *App) NCDiffCompare(req ncommander.DiffCompareRequest) (*ncommander.DiffSetView, error) {
	if a.ncManager == nil {
		return nil, errNCNotStarted
	}
	if !a.ensureSourceAuthenticated(req.LeftKind) || !a.ensureSourceAuthenticated(req.RightKind) {
		return nil, fmt.Errorf("kaynak bağlantısı doğrulanamadı")
	}
	return a.ncManager.StartDiffCompare(a.opCtx(), req)
}

// NCDiffCancel çalışan karşılaştırmayı iptal eder.
func (a *App) NCDiffCancel() {
	if a.ncManager != nil {
		a.ncManager.CancelDiffCompare()
	}
}

// NCDiffCurrent etkin fark listesinin özeti (yoksa null).
func (a *App) NCDiffCurrent() *ncommander.DiffSetView {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.CurrentDiff()
}

// NCDiffClear fark listesini kaldırır.
func (a *App) NCDiffClear() {
	if a.ncManager != nil {
		a.ncManager.ClearDiff()
	}
}

// NCDiffDirMarks bir paneldeki klasörün çocuk işaretleri (ad → durum ya da
// "contains"); klasör karşılaştırılan kökün dışındaysa boş.
func (a *App) NCDiffDirMarks(side string, dirPath string) map[string]string {
	if a.ncManager == nil {
		return map[string]string{}
	}
	return a.ncManager.DiffDirMarks(ncommander.DiffSide(side), dirPath)
}

// NCDiffItems fark öğelerinin bir sayfası (filter: all | left_only |
// right_only | modified | conflict | blocked).
func (a *App) NCDiffItems(filter string, offset int, limit int) ncommander.DiffItemsPage {
	if a.ncManager == nil {
		return ncommander.DiffItemsPage{Items: []ncommander.DiffItem{}}
	}
	return a.ncManager.DiffItems(filter, offset, limit)
}

// NCDiffPreview onay penceresi için iş önizlemesi.
func (a *App) NCDiffPreview(req ncommander.DiffJobRequest) (*ncommander.DiffJobPreview, error) {
	if a.ncManager == nil {
		return nil, errNCNotStarted
	}
	return a.ncManager.PreviewDiffJob(req)
}

// NCDiffStartJob fark listesinden iş(ler)i NC kuyruğuna ekler. Sonuç,
// kuyruğa giren işlerin kimliklerini ve varsa hatayı birlikte taşır (bir iş
// başlatılamasa da öncekiler kuyrukta kalır).
func (a *App) NCDiffStartJob(req ncommander.DiffJobRequest) ncommander.DiffJobStartResult {
	res := ncommander.DiffJobStartResult{JobIDs: []string{}}
	if a.ncManager == nil {
		res.Error = errNCNotStarted.Error()
		return res
	}
	cur := a.ncManager.CurrentDiff()
	if cur == nil {
		res.Error = "etkin bir karşılaştırma yok"
		return res
	}
	if !a.ensureSourceAuthenticated(cur.Left.SourceKind) || !a.ensureSourceAuthenticated(cur.Right.SourceKind) {
		res.Error = "kaynak bağlantısı doğrulanamadı"
		return res
	}
	ids, err := a.ncManager.StartDiffJob(a.opCtx(), req)
	if len(ids) > 0 {
		res.JobIDs = ids
	}
	if err != nil {
		res.Error = err.Error()
	}
	return res
}

// noteDownloadTabTarget: İndirme/Senkronizasyon sekmesinin bir işi yerel
// hedef klasöre (ve altına) yazar; karşılaştırılan bir kök orada (ya da
// altında, üstünde) ise fark listesi eskir.
func (a *App) noteDownloadTabTarget(localBasePath string) {
	a.noteNCMutations("local", []string{localBasePath})
}

// noteDriveTabTarget: Yükleme sekmesi ve Drive mükerrer klasör birleştirme
// varsayılan Drive hesabında bir klasör kimliğine yazar. Kimliğin sanal
// yolu bilinmediğinden Drive kökü ("/") bildirilir: bu hesabın bir kökünü
// karşılaştıran liste her durumda eskir (temkinli yön).
func (a *App) noteDriveTabTarget() {
	a.noteNCMutations("gdrive", []string{"/"})
}

// noteNCMutations: NC'de elle değiştirilen yollar (silme, birleştirme …);
// karşılaştırılan köklere dokunan varsa fark listesi eskir.
func (a *App) noteNCMutations(sourceKind string, paths []string) {
	if a.ncManager == nil {
		return
	}
	for _, p := range paths {
		a.ncManager.NoteMutation(sourceKind, p)
	}
}
