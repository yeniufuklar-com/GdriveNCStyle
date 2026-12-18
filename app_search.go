package main

// Dosya arama için Wails bağlamaları. İnce sarmalayıcılardır; kurallar
// pkg/ncommander/search_*.go ve pkg/config/search_aliases.go'da.

import (
	"fmt"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func toNCSearchAliases(in []config.SearchAlias) []ncommander.SearchAlias {
	out := make([]ncommander.SearchAlias, 0, len(in))
	for _, a := range in {
		out = append(out, ncommander.SearchAlias{Name: a.Name, Patterns: append([]string(nil), a.Patterns...)})
	}
	return out
}

// NCSearchStart aramayı başlatır (ilerleme: nc:search_progress, değişiklik:
// nc:search_changed). İstekte rumuz yoksa kayıtlı rumuzlar kullanılır.
func (a *App) NCSearchStart(req ncommander.SearchRequest) (*ncommander.SearchSetView, error) {
	if a.ncManager == nil {
		return nil, errNCNotStarted
	}
	if !a.ensureSourceAuthenticated(req.SourceKind) {
		return nil, fmt.Errorf("kaynak bağlantısı doğrulanamadı")
	}
	if len(req.Aliases) == 0 {
		list, err := config.LoadSearchAliases()
		if err != nil {
			return nil, err
		}
		req.Aliases = toNCSearchAliases(list)
	}
	return a.ncManager.StartSearch(a.opCtx(), req)
}

// NCSearchCancel süren aramayı durdurur; bulunanlar kalır.
func (a *App) NCSearchCancel() {
	if a.ncManager != nil {
		a.ncManager.CancelSearch()
	}
}

// NCSearchCurrent etkin aramanın özeti (yoksa null).
func (a *App) NCSearchCurrent() *ncommander.SearchSetView {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.CurrentSearch()
}

// NCSearchClear aramayı iptal eder ve sonuçları siler.
func (a *App) NCSearchClear() {
	if a.ncManager != nil {
		a.ncManager.ClearSearch()
	}
}

// NCSearchPage sonuçların süzülmüş ve sıralanmış bir sayfası.
func (a *App) NCSearchPage(view ncommander.SearchView, offset int, limit int) ncommander.SearchPage {
	if a.ncManager == nil {
		return ncommander.SearchPage{Rows: []ncommander.SearchItem{}}
	}
	return a.ncManager.SearchPage(view, offset, limit)
}

// NCSearchResolveIDs görünümdeki tüm öğelerin kimlikleri ("tümünü seç").
func (a *App) NCSearchResolveIDs(view ncommander.SearchView) []int64 {
	if a.ncManager == nil {
		return []int64{}
	}
	return a.ncManager.SearchResolveIDs(view)
}

// NCSearchPreviewJob kopyala/taşı/sil onayı için özet.
func (a *App) NCSearchPreviewJob(req ncommander.SearchJobRequest) (*ncommander.SearchJobPreview, error) {
	if a.ncManager == nil {
		return nil, errNCNotStarted
	}
	if req.Op != "delete" && !a.ensureSourceAuthenticated(req.TargetKind) {
		return nil, fmt.Errorf("hedef kaynak bağlantısı doğrulanamadı")
	}
	return a.ncManager.PreviewSearchJob(a.opCtx(), req)
}

// NCSearchStartJob işi NC kuyruğuna ekler.
func (a *App) NCSearchStartJob(req ncommander.SearchJobRequest) ([]string, error) {
	if a.ncManager == nil {
		return []string{}, errNCNotStarted
	}
	if req.Op != "delete" && !a.ensureSourceAuthenticated(req.TargetKind) {
		return []string{}, fmt.Errorf("hedef kaynak bağlantısı doğrulanamadı")
	}
	ids, err := a.ncManager.StartSearchJob(a.opCtx(), req)
	if ids == nil {
		ids = []string{}
	}
	return ids, err
}

// NCSearchHashPreview "Aynıları bul" onayı için okunacak bayt miktarı.
func (a *App) NCSearchHashPreview(searchID string, ids []int64, view *ncommander.SearchView) (*ncommander.SearchHashPreview, error) {
	if a.ncManager == nil {
		return nil, errNCNotStarted
	}
	return a.ncManager.PreviewFindDuplicates(searchID, ids, view)
}

// NCSearchFindDuplicates denetimi başlatır (ilerleme: nc:search_hash_progress).
func (a *App) NCSearchFindDuplicates(searchID string, ids []int64, view *ncommander.SearchView) error {
	if a.ncManager == nil {
		return errNCNotStarted
	}
	return a.ncManager.StartFindDuplicates(a.opCtx(), searchID, ids, view)
}

// NCSearchCancelDuplicates süren denetimi durdurur.
func (a *App) NCSearchCancelDuplicates() {
	if a.ncManager != nil {
		a.ncManager.CancelFindDuplicates()
	}
}

// NCSearchSelectAllButOne her gruptan biri hariç tüm kopyaların kimlikleri.
func (a *App) NCSearchSelectAllButOne(searchID string, groupIDs []int, keep string) []int64 {
	if a.ncManager == nil {
		return []int64{}
	}
	return a.ncManager.SelectAllButOne(searchID, groupIDs, keep)
}

// NCSearchAliasesGet kayıtlı rumuzlar (dosya yoksa varsayılanlar yazılır).
func (a *App) NCSearchAliasesGet() ([]config.SearchAlias, error) {
	return config.LoadSearchAliases()
}

// NCSearchAliasesSave rumuz listesini doğrular ve kaydeder.
func (a *App) NCSearchAliasesSave(list []config.SearchAlias) error {
	return config.SaveSearchAliases(list)
}
