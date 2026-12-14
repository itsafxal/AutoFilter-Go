package search

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/itsafxal/AutoFilter-Go/internal/cache"
	"github.com/itsafxal/AutoFilter-Go/internal/database"
	appsql "github.com/itsafxal/AutoFilter-Go/internal/database/sql"
	"golang.org/x/sync/singleflight"
)

// SearchService defines the contract for movie search and suggestion queries.
type SearchService interface {
	Search(ctx context.Context, query string, limit, offset int, filter SearchFilter) (*SearchResult, error)
	GetSuggestions(ctx context.Context, query string, limit int) ([]string, error)
	GetLatest(ctx context.Context, limit int) ([]MediaFile, error)
}

// Service implements the SearchService against the high-speed SQLite runtime cache.
type Service struct {
	dbManager   *database.DatabaseManager
	logger      *slog.Logger
	resultCache *cache.Cache[string, *SearchResult]
	sugCache    *cache.Cache[string, []string]
	sfGroup     singleflight.Group
	imdb        *imdbSuggester
	imdbEnabled bool
}

// NewService creates a new SearchService instance.
func NewService(dbManager *database.DatabaseManager, logger *slog.Logger) *Service {
	return &Service{
		dbManager:   dbManager,
		logger:      logger,
		resultCache: cache.New[string, *SearchResult](350, 5*time.Minute),
		sugCache:    cache.New[string, []string](300, 10*time.Minute),
		imdb:        newIMDbSuggester(),
		imdbEnabled: true,
	}
}

// ClearCache flushes cached search results, suggestions, and IMDb corrections.
func (s *Service) ClearCache() {
	if s == nil {
		return
	}
	if s.resultCache != nil {
		s.resultCache.Clear()
	}
	if s.sugCache != nil {
		s.sugCache.Clear()
	}
	if s.imdb != nil && s.imdb.cache != nil {
		s.imdb.cache.Clear()
	}
}

// SetIMDbEnabled toggles Tier-3 IMDb spelling auto-correction.
func (s *Service) SetIMDbEnabled(enabled bool) {
	if s != nil {
		s.imdbEnabled = enabled
	}
}

// Search executes a fast indexed query against SQLite with no COUNT(*) table scan overhead.
func (s *Service) Search(ctx context.Context, query string, limit, offset int, filter SearchFilter) (*SearchResult, error) {
	intent := ParseQueryIntent(query)
	if filter.Language == "" && intent.Language != "" {
		filter.Language = intent.Language
	}
	if filter.Quality == "" && intent.Quality != "" {
		filter.Quality = intent.Quality
	}

	searchTitle := intent.CleanTitle
	if searchTitle == "" {
		searchTitle = query
	}

	norm := NormalizeText(searchTitle)
	if norm == "" {
		norm = NormalizeText(query)
	}
	if norm == "" {
		return &SearchResult{Query: query}, nil
	}

	if limit <= 0 {
		limit = 8
	}
	if offset < 0 {
		offset = 0
	}

	cacheKey := fmt.Sprintf("%s:%d:%d:%s:%s", norm, limit, offset, strings.ToLower(filter.Language), strings.ToLower(filter.Quality))
	if res, ok := s.resultCache.Get(cacheKey); ok && res != nil {
		return res, nil
	}

	val, err, _ := s.sfGroup.Do(cacheKey, func() (any, error) {
		if res, ok := s.resultCache.Get(cacheKey); ok && res != nil {
			return res, nil
		}
		execCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		return s.executeSearch(execCtx, query, searchTitle, norm, cacheKey, limit, offset, filter, true)
	})
	if err != nil {
		return nil, err
	}
	if res, ok := val.(*SearchResult); ok {
		return res, nil
	}
	return &SearchResult{Query: query}, nil
}

func (s *Service) executeSearch(ctx context.Context, query, searchTitle, norm, cacheKey string, limit, offset int, filter SearchFilter, allowIMDb bool) (*SearchResult, error) {
	intent := ParseQueryIntent(query)
	if filter.Language == "" && intent.Language != "" {
		filter.Language = intent.Language
	}
	if filter.Quality == "" && intent.Quality != "" {
		filter.Quality = intent.Quality
	}

	splitQuery := SplitCamelCaseAndNumbers(searchTitle)
	normSplit := NormalizeText(splitQuery)
	compact := NormalizeCompact(searchTitle)

	tokens := ExtractMeaningfulTokens(normSplit)
	if len(tokens) == 0 {
		tokens = strings.Fields(normSplit)
	}
	if len(tokens) == 0 {
		tokens = ExtractMeaningfulTokens(norm)
	}
	if len(tokens) == 0 {
		tokens = strings.Fields(norm)
	}

	db := s.dbManager.SQLManager().DB()
	if db == nil {
		return nil, fmt.Errorf("sqlite database is not initialized")
	}

	const maxCandidates = 500
	matchTier := "strict"

	candidatesMap := make(map[string]MediaFile)
	addCandidates := func(recs []MediaFile) {
		for _, r := range recs {
			if _, exists := candidatesMap[r.FileID]; !exists {
				candidatesMap[r.FileID] = r
			}
		}
	}

	var allStrictFiles []MediaFile
	var matchedFiles []MediaFile
	evaluate := func() {
		if len(candidatesMap) == 0 {
			return
		}
		candidateRecords := make([]MediaFile, 0, len(candidatesMap))
		for _, rec := range candidatesMap {
			candidateRecords = append(candidateRecords, rec)
		}
		allStrictFiles = FilterAndRankStrict(searchTitle, candidateRecords)
		if len(allStrictFiles) == 0 && searchTitle != query {
			allStrictFiles = FilterAndRankStrict(query, candidateRecords)
		}
		if len(allStrictFiles) == 0 && splitQuery != searchTitle {
			allStrictFiles = FilterAndRankStrict(splitQuery, candidateRecords)
		}
		if len(allStrictFiles) == 0 {
			allStrictFiles = FilterAndRankStrict(normSplit, candidateRecords)
		}

		matchedFiles = allStrictFiles
		if filter.Language != "" || filter.Quality != "" {
			matchedFiles = FilterByMediaFilter(allStrictFiles, filter)
		}
	}

	// 0. Boundary-first FTS5 query so short common words ("Leo", "King") aren't crowded out by substring matches
	if bSQL, bArgs, canB := s.buildBoundaryFTSQuery(tokens, maxCandidates, 0); canB {
		recs, _, _ := s.queryRows(ctx, db, bSQL, bArgs, maxCandidates)
		addCandidates(recs)
		evaluate()
	}

	// 1. Primary ultra-fast candidate query across file_name+caption using FTS5 trigram index
	if len(matchedFiles) == 0 {
		ftsSQL, ftsArgs, canUseFTS := s.buildFTSQuery(tokens, filter, maxCandidates, 0)
		if canUseFTS {
			recs, _, _ := s.queryRows(ctx, db, ftsSQL, ftsArgs, maxCandidates)
			addCandidates(recs)
			evaluate()
		}
	}

	// 1b. If no matching files yet, and norm is different from normSplit, try FTS on norm tokens
	if len(matchedFiles) == 0 && norm != normSplit {
		normTokens := ExtractMeaningfulTokens(norm)
		if len(normTokens) > 0 {
			if ftsSQL2, ftsArgs2, canFTS2 := s.buildFTSQuery(normTokens, filter, maxCandidates, 0); canFTS2 {
				recs, _, _ := s.queryRows(ctx, db, ftsSQL2, ftsArgs2, maxCandidates)
				addCandidates(recs)
				evaluate()
			}
		}
	}

	// 1c. Acronym FTS5 search (e.g. user searched "K.G.F" or "KGF" -> compact "kgf")
	if len(matchedFiles) == 0 && len(compact) >= 3 {
		if acroSQL, acroArgs, canAcro := s.buildFTSQuery([]string{compact}, filter, maxCandidates, 0); canAcro {
			recs, _, _ := s.queryRows(ctx, db, acroSQL, acroArgs, maxCandidates)
			addCandidates(recs)
			evaluate()
		}
	}

	// 2. Boundary-aware LIKE query (crucial for <= 2-char titles like "Up", "96", "PK", "It")
	if len(matchedFiles) == 0 {
		bLikeSQL, bLikeArgs := s.buildBoundaryLikeQuery(tokens, maxCandidates, 0, false)
		recs, _, _ := s.queryRows(ctx, db, bLikeSQL, bLikeArgs, maxCandidates)
		addCandidates(recs)
		evaluate()
	}

	// 2a. Broad LIKE query on file_name if still no matching files
	if len(matchedFiles) == 0 {
		likeSQL, likeArgs := s.buildLikeQuery(tokens, filter, maxCandidates, 0, false)
		recs, _, _ := s.queryRows(ctx, db, likeSQL, likeArgs, maxCandidates)
		addCandidates(recs)
		evaluate()
	}

	// 2b. Acronym LIKE query for spaced/dotted acronyms ("k g f" or compact "kgf"/"pk" -> "K.G.F", "P.K")
	if len(matchedFiles) == 0 {
		var acroPatterns []string
		if len(tokens) > 1 {
			allSingle := true
			for _, tok := range tokens {
				if len([]rune(tok)) > 1 {
					allSingle = false
					break
				}
			}
			if allSingle {
				acroPatterns = append(acroPatterns, "%"+strings.Join(tokens, "%")+"%")
			}
		} else if len(compact) >= 2 && len(compact) <= 6 {
			isAllASCIILetters := true
			letters := make([]string, 0, len(compact))
			for _, ch := range compact {
				if ch < 'a' || ch > 'z' {
					isAllASCIILetters = false
					break
				}
				letters = append(letters, string(ch))
			}
			if isAllASCIILetters {
				acroPatterns = append(acroPatterns,
					"%"+strings.Join(letters, ".")+"%",
					"%"+strings.Join(letters, " ")+"%",
					"%"+strings.Join(letters, `\_`)+"%",
					"%"+strings.Join(letters, "-")+"%",
				)
			}
		}
		if len(acroPatterns) > 0 {
			var patClauses []string
			var acroArgs []any
			for _, p := range acroPatterns {
				patClauses = append(patClauses, `(file_name LIKE ? ESCAPE '\' OR COALESCE(caption,'') LIKE ? ESCAPE '\')`)
				acroArgs = append(acroArgs, p, p)
			}
			acroSQL := fmt.Sprintf(`
				SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
				FROM media
				WHERE %s
				ORDER BY +date_saved DESC
				LIMIT ? OFFSET 0;
			`, strings.Join(patClauses, " OR "))
			acroArgs = append(acroArgs, maxCandidates)
			recs, _, _ := s.queryRows(ctx, db, acroSQL, acroArgs, maxCandidates)
			addCandidates(recs)
			evaluate()
		}
	}

	// 2c. Prefix & Phonetic Trigram query for minor typos/transliterations (e.g. "Inceptin" -> "incep", "dhrishyam" -> "dri")
	if len(matchedFiles) == 0 {
		seenPrefixes := make(map[string]struct{})
		var candidatesToTry []string
		for _, tok := range tokens {
			if len(tok) >= 5 {
				p := tok[:4]
				if _, ok := seenPrefixes[p]; !ok {
					seenPrefixes[p] = struct{}{}
					candidatesToTry = append(candidatesToTry, p)
				}
			}
			if pk := PhoneticKey(tok); len(pk) >= 3 && pk != tok {
				p := pk
				if len(p) > 4 {
					p = p[:4]
				} else if len(p) >= 3 {
					p = p[:3]
				}
				if _, ok := seenPrefixes[p]; !ok {
					seenPrefixes[p] = struct{}{}
					candidatesToTry = append(candidatesToTry, p)
				}
			}
		}
		for _, prefix := range candidatesToTry {
			if pSQL, pArgs, canP := s.buildFTSQuery([]string{prefix}, filter, 300, 0); canP {
				recs, _, _ := s.queryRows(ctx, db, pSQL, pArgs, 300)
				addCandidates(recs)
				evaluate()
				if len(matchedFiles) > 0 {
					break
				}
			}
		}
	}

	// 2d. Targeted SQL filter fallback when strict matches exist overall, yet >500 unfiltered candidates excluded the requested language/quality
	if len(matchedFiles) == 0 && len(allStrictFiles) > 0 && (filter.Language != "" || filter.Quality != "") {
		if tSQL, tArgs, ok := s.buildFilteredFTSQuery(tokens, filter, maxCandidates); ok {
			recs, _, _ := s.queryRows(ctx, db, tSQL, tArgs, maxCandidates)
			addCandidates(recs)
			evaluate()
		}
	}

	// 3. Fallback to caption (boundary + broad) if no strict title matches yet
	if len(matchedFiles) == 0 && len(allStrictFiles) == 0 {
		bCapSQL, bCapArgs := s.buildBoundaryLikeQuery(tokens, maxCandidates, 0, true)
		recs, _, _ := s.queryRows(ctx, db, bCapSQL, bCapArgs, maxCandidates)
		addCandidates(recs)
		evaluate()
		if len(matchedFiles) == 0 && len(allStrictFiles) == 0 {
			capSQL, capArgs := s.buildLikeQuery(tokens, filter, maxCandidates, 0, true)
			recs, _, _ = s.queryRows(ctx, db, capSQL, capArgs, maxCandidates)
			addCandidates(recs)
			evaluate()
		}
	}

	// 4. Fallback to authoritative MongoDB media shards if SQLite returned no matches
	// OR while initial background sync is still populating SQLite.
	syncIncomplete := s.dbManager != nil && !s.dbManager.IsSyncComplete()
	if (len(matchedFiles) == 0 || (syncIncomplete && len(matchedFiles) < limit)) && s.dbManager != nil && s.dbManager.MongoMediaRepo() != nil {
		mongoDocs, mErr := s.dbManager.MongoMediaRepo().Search(ctx, searchTitle, 100)
		if (mErr != nil || len(mongoDocs) == 0) && searchTitle != query {
			mongoDocs, mErr = s.dbManager.MongoMediaRepo().Search(ctx, query, 100)
		}
		if (mErr != nil || len(mongoDocs) == 0) && splitQuery != searchTitle {
			mongoDocs, mErr = s.dbManager.MongoMediaRepo().Search(ctx, splitQuery, 100)
		}
		if (mErr != nil || len(mongoDocs) == 0) && len(tokens) > 0 {
			// Fallback: search MongoDB using meaningful tokens (e.g. without stopwords like "The")
			mongoDocs, mErr = s.dbManager.MongoMediaRepo().Search(ctx, strings.Join(tokens, " "), 100)
		}
		if (mErr != nil || len(mongoDocs) == 0) && norm != searchTitle && norm != query {
			mongoDocs, mErr = s.dbManager.MongoMediaRepo().Search(ctx, norm, 100)
		}
		if mErr == nil && len(mongoDocs) > 0 {
			var mongoCandidates []MediaFile
			for _, doc := range mongoDocs {
				mf := MediaFile{
					FileID:    doc.FileID,
					FileRef:   doc.FileRef,
					FileName:  doc.FileName,
					FileSize:  doc.FileSize,
					Size:      doc.Size,
					FileType:  doc.FileType,
					MimeType:  doc.MimeType,
					Caption:   doc.Caption,
					DateSaved: doc.Date,
				}
				mongoCandidates = append(mongoCandidates, mf)
			}
			addCandidates(mongoCandidates)
			evaluate()
			// Opportunistically cache to SQLite in a single background batch
			if len(mongoCandidates) > 0 && s.dbManager != nil && s.dbManager.SqlMediaRepo() != nil {
				go func(candidates []MediaFile) {
					recs := make([]appsql.MediaRecord, 0, len(candidates))
					for _, rec := range candidates {
						recs = append(recs, appsql.MediaRecord{
							FileID:    rec.FileID,
							FileRef:   rec.FileRef,
							FileName:  rec.FileName,
							FileSize:  rec.FileSize,
							Size:      rec.Size,
							FileType:  rec.FileType,
							MimeType:  rec.MimeType,
							Caption:   rec.Caption,
							DateSaved: rec.DateSaved,
						})
					}
					_ = s.dbManager.SqlMediaRepo().BulkSaveMedia(context.Background(), recs)
				}(mongoCandidates)
			}
		}
	}

	// Tier 2: Soft / subtitle-tolerant match ONLY when Tier 1 found zero matching titles
	if len(allStrictFiles) == 0 && len(candidatesMap) > 0 {
		candidateRecords := make([]MediaFile, 0, len(candidatesMap))
		for _, rec := range candidatesMap {
			candidateRecords = append(candidateRecords, rec)
		}
		softFiles := FilterAndRankSoft(searchTitle, candidateRecords)
		if len(softFiles) == 0 && searchTitle != query {
			softFiles = FilterAndRankSoft(query, candidateRecords)
		}
		if len(softFiles) > 0 {
			matchTier = "soft"
			allStrictFiles = softFiles
			matchedFiles = softFiles
			if filter.Language != "" || filter.Quality != "" {
				matchedFiles = FilterByMediaFilter(softFiles, filter)
			}
		}
	}

	// Tier 3: IMDb live spelling auto-correction ONLY when Tier 1 + Tier 2 found zero matching titles
	if len(allStrictFiles) == 0 && allowIMDb && s.imdbEnabled && s.imdb != nil && len(norm) >= 4 {
		imdbTitles := s.imdb.SuggestTitles(ctx, searchTitle, 3)
		for _, candTitle := range imdbTitles {
			candNorm := NormalizeText(candTitle)
			if candNorm == "" || candNorm == norm {
				continue
			}
			if ComputeSimilarity(norm, candNorm) < 0.50 {
				continue
			}
			corrRes, corrErr := s.executeSearch(ctx, candTitle, candTitle, candNorm, "", limit, offset, filter, false)
			if corrErr == nil && corrRes != nil && len(corrRes.Files) > 0 {
				corrRes.CorrectedFrom = query
				corrRes.MatchTier = "imdb"
				if cacheKey != "" {
					s.resultCache.Set(cacheKey, corrRes)
				}
				return corrRes, nil
			}
		}
	}

	// If no records found
	if len(matchedFiles) == 0 {
		if len(allStrictFiles) > 0 && filter.Language != "" {
			movies := GroupFilesIntoCanonicalMovies(allStrictFiles, query, intent)
			availLangs := collectAvailableLanguages(movies)
			res := &SearchResult{
				Query:              query,
				CleanQuery:         norm,
				Files:              []MediaFile{},
				Movies:             movies,
				Total:              0,
				Offset:             offset,
				Page:               1,
				TotalPages:         0,
				HasNext:            false,
				HasPrev:            offset > 0,
				RequestedLanguage:  filter.Language,
				LanguageMatched:    false,
				AvailableLanguages: availLangs,
			}
			s.resultCache.Set(cacheKey, res)
			return res, nil
		}

		emptyRes := &SearchResult{
			Query:             query,
			CleanQuery:        norm,
			Files:             []MediaFile{},
			Total:             0,
			Offset:            offset,
			Page:              1,
			TotalPages:        0,
			HasNext:           false,
			HasPrev:           offset > 0,
			RequestedLanguage: filter.Language,
			LanguageMatched:   false,
		}
		s.resultCache.Set(cacheKey, emptyRes)
		return emptyRes, nil
	}

	total := int64(len(matchedFiles))
	totalPages := (len(matchedFiles) + limit - 1) / limit
	page := (offset / limit) + 1

	var files []MediaFile
	if offset < len(matchedFiles) {
		end := offset + limit
		if end > len(matchedFiles) {
			end = len(matchedFiles)
		}
		files = matchedFiles[offset:end]
	}

	hasNext := (offset + limit) < len(matchedFiles)
	nextOffset := 0
	if hasNext {
		nextOffset = offset + limit
	}
	prevOffset := 0
	if offset > 0 {
		prevOffset = offset - limit
		if prevOffset < 0 {
			prevOffset = 0
		}
	}

	groupedMovies := GroupFilesIntoCanonicalMovies(allStrictFiles, query, intent)
	availLangs := collectAvailableLanguages(groupedMovies)

	result := &SearchResult{
		Query:              query,
		CleanQuery:         norm,
		Files:              files,
		Movies:             groupedMovies,
		Total:              total,
		Offset:             offset,
		NextOffset:         nextOffset,
		PrevOffset:         prevOffset,
		Page:               page,
		TotalPages:         totalPages,
		HasNext:            hasNext,
		HasPrev:            offset > 0,
		RequestedLanguage:  filter.Language,
		LanguageMatched:    true,
		AvailableLanguages: availLangs,
		MatchTier:          matchTier,
	}
	if cacheKey != "" {
		s.resultCache.Set(cacheKey, result)
	}
	return result, nil
}

func (s *Service) queryRows(ctx context.Context, db *sql.DB, query string, args []any, limit int) ([]MediaFile, bool, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	var records []MediaFile
	for rows.Next() {
		var f MediaFile
		var dateSaved sql.NullTime
		if err := rows.Scan(
			&f.FileID,
			&f.FileRef,
			&f.FileName,
			&f.FileSize,
			&f.Size,
			&f.FileType,
			&f.MimeType,
			&f.Caption,
			&dateSaved,
		); err != nil {
			continue
		}
		if dateSaved.Valid {
			f.DateSaved = dateSaved.Time
		}
		records = append(records, f)
	}

	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	hasNext := false
	if len(records) > limit {
		hasNext = true
		records = records[:limit]
	}

	return records, hasNext, nil
}

func escapeLikeLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func buildBoundaryCondition(colExpr, token string) (string, []any) {
	clause := fmt.Sprintf(
		"(LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR "+
			"LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR "+
			"LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR "+
			"LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\' OR LOWER(%s) LIKE ? ESCAPE '\\')",
		colExpr, colExpr, colExpr, colExpr, colExpr, colExpr,
		colExpr, colExpr, colExpr, colExpr, colExpr, colExpr,
	)
	t := escapeLikeLiteral(strings.ToLower(token))
	args := []any{
		t + " %",
		t + ".%",
		t + `\_%`,
		"% " + t + " %",
		"% " + t + ".%",
		"% " + t + `\_%`,
		"%." + t + ".%",
		`%\_` + t + " %",
		`%\_` + t + ".%",
		`%\_` + t + `\_%`,
		"%-" + t + "-%",
		"%[" + t + "]%",
	}
	// Also keep "(token)" boundary match
	clause = strings.TrimSuffix(clause, ")") + fmt.Sprintf(" OR LOWER(%s) LIKE ? ESCAPE '\\')", colExpr)
	args = append(args, "%("+t+")%")
	return clause, args
}

func (s *Service) buildBoundaryFTSQuery(tokens []string, limitPlusOne, offset int) (string, []any, bool) {
	var ftsTokens []string
	var boundaryTargets []string

	for _, token := range tokens {
		clean := strings.TrimSpace(token)
		if len(clean) >= 3 {
			escaped := strings.ReplaceAll(clean, `"`, `""`)
			ftsTokens = append(ftsTokens, fmt.Sprintf("%q", escaped))
			if len(clean) <= 5 {
				boundaryTargets = append(boundaryTargets, clean)
			}
		}
	}

	if len(ftsTokens) == 0 || len(boundaryTargets) == 0 {
		return "", nil, false
	}

	var args []any
	args = append(args, strings.Join(ftsTokens, " AND "))

	var boundaryClauses []string
	for _, tok := range boundaryTargets {
		c1, a1 := buildBoundaryCondition("m.file_name", tok)
		c2, a2 := buildBoundaryCondition("COALESCE(m.caption,'')", tok)
		boundaryClauses = append(boundaryClauses, "("+c1+" OR "+c2+")")
		args = append(args, a1...)
		args = append(args, a2...)
	}

	query := fmt.Sprintf(`
		SELECT m.file_id, m.file_ref, m.file_name, m.file_size, m.size, m.file_type, m.mime_type, m.caption, m.date_saved
		FROM media_fts f
		JOIN media m ON m.rowid = f.rowid
		WHERE media_fts MATCH ?
		AND %s
		ORDER BY bm25(media_fts), +m.date_saved DESC
		LIMIT ? OFFSET ?;
	`, strings.Join(boundaryClauses, " AND "))

	args = append(args, limitPlusOne, offset)
	return query, args, true
}

func (s *Service) buildBoundaryLikeQuery(tokens []string, limitPlusOne, offset int, searchCaption bool) (string, []any) {
	col := "file_name"
	if searchCaption {
		col = "COALESCE(caption,'')"
	}

	var clauses []string
	var args []any
	for _, tok := range tokens {
		c, a := buildBoundaryCondition(col, tok)
		clauses = append(clauses, c)
		args = append(args, a...)
	}

	whereClause := "1=1"
	if len(clauses) > 0 {
		whereClause = strings.Join(clauses, " AND ")
	}

	query := fmt.Sprintf(`
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		WHERE %s
		ORDER BY +date_saved DESC
		LIMIT ? OFFSET ?;
	`, whereClause)

	args = append(args, limitPlusOne, offset)
	return query, args
}

func (s *Service) buildFTSQuery(tokens []string, filter SearchFilter, limitPlusOne, offset int) (string, []any, bool) {
	var ftsTokens []string
	var shortTokens []string

	for _, token := range tokens {
		clean := strings.TrimSpace(token)
		if len(clean) >= 3 {
			escaped := strings.ReplaceAll(clean, `"`, `""`)
			ftsTokens = append(ftsTokens, fmt.Sprintf("%q", escaped))
		} else if len(clean) > 0 {
			shortTokens = append(shortTokens, clean)
		}
	}

	if len(ftsTokens) == 0 {
		return "", nil, false
	}

	ftsMatchExpr := strings.Join(ftsTokens, " AND ")
	var whereConditions []string
	var args []any

	args = append(args, ftsMatchExpr)

	for _, token := range shortTokens {
		if len(token) == 1 && unicode.IsDigit(rune(token[0])) {
			whereConditions = append(whereConditions,
				`(m.file_name LIKE ? OR m.file_name LIKE ? OR m.file_name LIKE ? OR m.file_name LIKE ? ESCAPE '\' OR m.file_name LIKE ? OR COALESCE(m.caption,'') LIKE ?)`)
			args = append(args,
				"%."+token+".%",
				"% "+token+" %",
				"%-"+token+"-%",
				`%\_`+token+`\_%`,
				"%"+token+"%",
				"%"+token+"%",
			)
		} else if token == "am" || token == "im" || token == "m" {
			whereConditions = append(whereConditions,
				"(m.file_name LIKE ? OR m.file_name LIKE ? OR m.file_name LIKE ? OR m.file_name LIKE ? OR COALESCE(m.caption,'') LIKE ? OR COALESCE(m.caption,'') LIKE ?)")
			args = append(args, "%am%", "%im%", "%i'm%", "%i m%", "%am%", "%im%")
		} else {
			whereConditions = append(whereConditions, "(m.file_name LIKE ? OR COALESCE(m.caption,'') LIKE ?)")
			args = append(args, "%"+token+"%", "%"+token+"%")
		}
	}

	extraWhere := ""
	if len(whereConditions) > 0 {
		extraWhere = "AND " + strings.Join(whereConditions, " AND ")
	}

	query := fmt.Sprintf(`
		SELECT m.file_id, m.file_ref, m.file_name, m.file_size, m.size, m.file_type, m.mime_type, m.caption, m.date_saved
		FROM media_fts f
		JOIN media m ON m.rowid = f.rowid
		WHERE media_fts MATCH ?
		%s
		ORDER BY bm25(media_fts), +m.date_saved DESC
		LIMIT ? OFFSET ?;
	`, extraWhere)

	args = append(args, limitPlusOne, offset)
	return query, args, true
}

func (s *Service) buildFilteredFTSQuery(tokens []string, filter SearchFilter, limit int) (string, []any, bool) {
	var ftsTokens []string
	for _, token := range tokens {
		clean := strings.TrimSpace(token)
		if len(clean) >= 3 {
			escaped := strings.ReplaceAll(clean, `"`, `""`)
			ftsTokens = append(ftsTokens, fmt.Sprintf("%q", escaped))
		}
	}
	if len(ftsTokens) == 0 {
		return "", nil, false
	}

	var whereConditions []string
	args := []any{strings.Join(ftsTokens, " AND ")}

	if filter.Language != "" {
		lc, la := buildLanguageCondition("m", filter.Language)
		whereConditions = append(whereConditions, lc)
		args = append(args, la...)
	}
	if filter.Quality != "" {
		qc, qa := buildQualityCondition("m", filter.Quality)
		whereConditions = append(whereConditions, qc)
		args = append(args, qa...)
	}
	if len(whereConditions) == 0 {
		return "", nil, false
	}

	query := fmt.Sprintf(`
		SELECT m.file_id, m.file_ref, m.file_name, m.file_size, m.size, m.file_type, m.mime_type, m.caption, m.date_saved
		FROM media_fts f
		JOIN media m ON m.rowid = f.rowid
		WHERE media_fts MATCH ?
		AND %s
		ORDER BY bm25(media_fts), +m.date_saved DESC
		LIMIT ? OFFSET 0;
	`, strings.Join(whereConditions, " AND "))

	args = append(args, limit)
	return query, args, true
}

func (s *Service) buildLikeQuery(tokens []string, filter SearchFilter, limitPlusOne, offset int, searchCaption bool) (string, []any) {
	var whereConditions []string
	var args []any

	col := "file_name"
	if searchCaption {
		col = "caption"
	}

	for _, token := range tokens {
		if len(token) == 1 && unicode.IsDigit(rune(token[0])) {
			whereConditions = append(whereConditions, fmt.Sprintf("(%s LIKE ? OR %s LIKE ? OR %s LIKE ? OR %s LIKE ?)", col, col, col, col))
			args = append(args,
				"%."+token+".%",
				"% "+token+" %",
				"%-"+token+"-%",
				"%"+token+"%",
			)
		} else if token == "am" || token == "im" || token == "m" {
			whereConditions = append(whereConditions, fmt.Sprintf("(%s LIKE ? OR %s LIKE ? OR %s LIKE ? OR %s LIKE ?)", col, col, col, col))
			args = append(args, "%am%", "%im%", "%i'm%", "%i m%")
		} else {
			whereConditions = append(whereConditions, fmt.Sprintf("%s LIKE ?", col))
			args = append(args, "%"+token+"%")
		}
	}

	whereClause := "1=1"
	if len(whereConditions) > 0 {
		whereClause = strings.Join(whereConditions, " AND ")
	}

	query := fmt.Sprintf(`
		SELECT file_id, file_ref, file_name, file_size, size, file_type, mime_type, caption, date_saved
		FROM media
		WHERE %s
		ORDER BY +date_saved DESC
		LIMIT ? OFFSET ?;
	`, whereClause)

	args = append(args, limitPlusOne, offset)
	return query, args
}

// GetSuggestions generates spelling and movie title suggestions when exact search finds 0 results.
func (s *Service) GetSuggestions(ctx context.Context, query string, limit int) ([]string, error) {
	norm := NormalizeText(query)
	if norm == "" || len(norm) < 2 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}

	if sugs, ok := s.sugCache.Get(norm); ok {
		return sugs, nil
	}

	db := s.dbManager.SQLManager().DB()
	if db == nil {
		return nil, fmt.Errorf("sqlite database is not initialized")
	}

	tokens := ExtractMeaningfulTokens(norm)
	if len(tokens) == 0 {
		tokens = strings.Fields(norm)
	}
	if len(tokens) == 0 {
		return nil, nil
	}

	// 1. Fast FTS5 trigram candidate query (uses both original tokens and phonetic prefixes across file_name + caption)
	var ftsSugs []string
	ftsSeen := make(map[string]struct{})
	addFTSTerm := func(term string) {
		if len(term) < 3 {
			return
		}
		if _, ok := ftsSeen[term]; ok {
			return
		}
		ftsSeen[term] = struct{}{}
		escaped := strings.ReplaceAll(term, `"`, `""`)
		ftsSugs = append(ftsSugs, fmt.Sprintf("%q", escaped))
	}
	for _, tok := range tokens {
		addFTSTerm(tok)
		if len(tok) >= 4 {
			addFTSTerm(tok[:3])
		}
		if pk := PhoneticKey(tok); len(pk) >= 3 && pk != tok {
			addFTSTerm(pk)
			if len(pk) >= 4 {
				addFTSTerm(pk[:3])
			}
		}
	}

	var suggestions []string

	if len(ftsSugs) > 0 {
		ftsMatch := strings.Join(ftsSugs, " OR ")
		ftsQuery := `
			SELECT DISTINCT m.file_name, COALESCE(m.caption,'')
			FROM media_fts f
			JOIN media m ON m.rowid = f.rowid
			WHERE media_fts MATCH ?
			ORDER BY bm25(media_fts), +m.date_saved DESC
			LIMIT 250;
		`
		if rows, err := db.QueryContext(ctx, ftsQuery, ftsMatch); err == nil {
			suggestions = s.rankCandidateSuggestions(rows, norm, limit)
			_ = rows.Close()
		}
	}

	// 2. Fallback to LIKE candidate query across both file_name and caption
	if len(suggestions) == 0 {
		var orClauses []string
		var candidateArgs []any
		likeSeen := make(map[string]struct{})
		addLikeTerm := func(term string) {
			if _, ok := likeSeen[term]; ok {
				return
			}
			likeSeen[term] = struct{}{}
			orClauses = append(orClauses, "(file_name LIKE ? OR COALESCE(caption,'') LIKE ?)")
			pat := "%" + term + "%"
			candidateArgs = append(candidateArgs, pat, pat)
		}

		for _, tok := range tokens {
			if len(tok) >= 3 {
				addLikeTerm(tok)
			}
			if len(tok) >= 4 {
				addLikeTerm(tok[:3])
			}
			if pk := PhoneticKey(tok); len(pk) >= 3 && pk != tok {
				addLikeTerm(pk)
				if len(pk) >= 4 {
					addLikeTerm(pk[:3])
				}
			}
		}

		if len(orClauses) == 0 && len(tokens) > 0 {
			tok := tokens[0]
			orClauses = append(orClauses, "(file_name LIKE ? OR COALESCE(caption,'') LIKE ?)")
			candidateArgs = append(candidateArgs, tok+"%", tok+"%")
		}

		if len(orClauses) > 0 {
			likeQuery := fmt.Sprintf(`
				SELECT DISTINCT file_name, COALESCE(caption,'')
				FROM media
				WHERE %s
				ORDER BY +date_saved DESC
				LIMIT 250;
			`, strings.Join(orClauses, " OR "))

			if rows, err := db.QueryContext(ctx, likeQuery, candidateArgs...); err == nil {
				suggestions = s.rankCandidateSuggestions(rows, norm, limit)
				_ = rows.Close()
			}
		}
	}

	// Fallback to authoritative MongoDB candidate titles if SQLite produced no suggestions
	if len(suggestions) == 0 && s.dbManager != nil && s.dbManager.MongoMediaRepo() != nil && len(tokens) > 0 {
		candTitles, _ := s.dbManager.MongoMediaRepo().SearchCandidateTitles(ctx, tokens[0], 50)
		if len(candTitles) > 0 {
			type scoredSuggestion struct {
				title string
				score float64
			}
			seen := make(map[string]struct{})
			var candList []scoredSuggestion
			for _, rawName := range candTitles {
				rel := ParseRelease(rawName, norm)
				cleanTitle := rel.CleanTitle
				if cleanTitle == "" || len(cleanTitle) < 2 {
					cleanTitle = CleanReleaseName(rawName)
				}
				if cleanTitle == "" || len(cleanTitle) < 2 {
					cleanTitle = strings.TrimSpace(rawName)
				}
				key := strings.ToLower(cleanTitle)
				if _, exists := seen[key]; exists {
					continue
				}
				seen[key] = struct{}{}
				score := ComputeSimilarity(norm, cleanTitle)
				if score >= 0.45 {
					candList = append(candList, scoredSuggestion{title: cleanTitle, score: score})
				}
			}
			sort.SliceStable(candList, func(i, j int) bool {
				return candList[i].score > candList[j].score
			})
			for _, c := range candList {
				suggestions = append(suggestions, c.title)
				if len(suggestions) >= limit {
					break
				}
			}
		}
	}

	// Merge IMDb spell-check titles if local suggestions are sparse
	if len(suggestions) < limit && s.imdbEnabled && s.imdb != nil {
		existing := make(map[string]bool, len(suggestions))
		for _, sTitle := range suggestions {
			existing[strings.ToLower(sTitle)] = true
		}
		for _, imdbTitle := range s.imdb.SuggestTitles(ctx, query, limit) {
			k := strings.ToLower(imdbTitle)
			if existing[k] {
				continue
			}
			existing[k] = true
			suggestions = append(suggestions, imdbTitle)
			if len(suggestions) >= limit {
				break
			}
		}
	}

	if len(suggestions) > 0 {
		s.sugCache.Set(norm, suggestions)
	}
	return suggestions, nil
}

func scoreSuggestionTitle(norm, cleanTitle string) float64 {
	score := ComputeSimilarity(norm, cleanTitle)
	qTokens := ExtractMeaningfulTokens(norm)
	tTokens := ExtractMeaningfulTokens(NormalizeText(cleanTitle))
	if len(qTokens) == 0 || len(tTokens) == 0 {
		return score
	}
	phonMatches := 0
	for _, qt := range qTokens {
		qpk := PhoneticKey(qt)
		for _, tt := range tTokens {
			tpk := PhoneticKey(tt)
			if qpk != "" && qpk == tpk {
				phonMatches++
				break
			}
			if len([]rune(qpk)) >= 4 && len([]rune(tpk)) >= 4 && LevenshteinDistance(qpk, tpk) <= 1 {
				phonMatches++
				break
			}
		}
	}
	if phonMatches > 0 {
		phonScore := (float64(phonMatches) / float64(len(qTokens))) * 0.80
		if phonScore > score {
			score = phonScore
		}
	}
	return score
}

func (s *Service) rankCandidateSuggestions(rows *sql.Rows, norm string, limit int) []string {
	type scoredSuggestion struct {
		title string
		score float64
	}

	seen := make(map[string]struct{})
	var candidates []scoredSuggestion

	considerRaw := func(raw string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		rel := ParseRelease(raw, norm)
		cleanTitle := rel.CleanTitle
		if cleanTitle == "" || len(cleanTitle) < 2 {
			cleanTitle = CleanReleaseName(raw)
		}
		if cleanTitle == "" || len(cleanTitle) < 2 {
			cleanTitle = strings.TrimSpace(raw)
		}

		key := strings.ToLower(cleanTitle)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}

		score := scoreSuggestionTitle(norm, cleanTitle)
		if score >= 0.45 {
			candidates = append(candidates, scoredSuggestion{title: cleanTitle, score: score})
		}
	}

	for rows.Next() {
		var rawFileName, rawCaption string
		if err := rows.Scan(&rawFileName, &rawCaption); err != nil {
			continue
		}
		considerRaw(rawFileName)
		if rawCaption != "" && rawCaption != rawFileName {
			considerRaw(ExtractQueryTitle(rawCaption))
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	suggestions := make([]string, 0, limit)
	for _, cand := range candidates {
		suggestions = append(suggestions, cand.title)
		if len(suggestions) >= limit {
			break
		}
	}

	return suggestions
}

// GetLatest retrieves the most recently indexed media files up to limit.
func (s *Service) GetLatest(ctx context.Context, limit int) ([]MediaFile, error) {
	if s.dbManager == nil || s.dbManager.SqlMediaRepo() == nil {
		return nil, nil
	}
	recs, err := s.dbManager.SqlMediaRepo().GetLatestFiles(ctx, limit)
	if err != nil {
		return nil, err
	}
	files := make([]MediaFile, 0, len(recs))
	for _, r := range recs {
		files = append(files, MediaFile{
			FileID:    r.FileID,
			FileRef:   r.FileRef,
			FileName:  r.FileName,
			FileSize:  r.FileSize,
			Size:      r.Size,
			FileType:  r.FileType,
			MimeType:  r.MimeType,
			Caption:   r.Caption,
			DateSaved: r.DateSaved,
		})
	}
	return files, nil
}

func buildLanguageCondition(colPrefix, lang string) (string, []any) {
	lang = strings.ToLower(strings.TrimSpace(lang))
	var colName, colCap string
	if colPrefix != "" {
		colName = colPrefix + ".file_name"
		colCap = colPrefix + ".caption"
	} else {
		colName = "file_name"
		colCap = "caption"
	}

	var pats []string
	switch lang {
	case "malayalam":
		pats = []string{"%malayalam%", "%mal.%", "% mal %", "%-mal-%", "%[mal]%"}
	case "tamil":
		pats = []string{"%tamil%", "%tam.%", "% tam %", "%-tam-%", "%[tam]%"}
	case "hindi":
		pats = []string{"%hindi%", "%hin.%", "% hin %", "%-hin-%", "%[hin]%"}
	case "telugu":
		pats = []string{"%telugu%", "%tel.%", "% tel %", "%-tel-%", "%[tel]%"}
	case "kannada":
		pats = []string{"%kannada%", "%kan.%", "% kan %", "%-kan-%", "%[kan]%"}
	case "english":
		pats = []string{"%english%", "%eng.%", "% eng %", "%-eng-%", "%[eng]%"}
	case "multi":
		pats = []string{"%multi%", "%dual%"}
	default:
		pats = []string{"%" + lang + "%"}
	}

	var clauses []string
	var args []any
	for _, p := range pats {
		clauses = append(clauses, fmt.Sprintf("(%s LIKE ? OR %s LIKE ?)", colName, colCap))
		args = append(args, p, p)
	}

	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func buildQualityCondition(colPrefix, qual string) (string, []any) {
	qual = strings.ToLower(strings.TrimSpace(qual))
	var colName, colCap string
	if colPrefix != "" {
		colName = colPrefix + ".file_name"
		colCap = colPrefix + ".caption"
	} else {
		colName = "file_name"
		colCap = "caption"
	}

	var pats []string
	switch qual {
	case "480p":
		pats = []string{"%480p%"}
	case "720p":
		pats = []string{"%720p%"}
	case "1080p":
		pats = []string{"%1080p%"}
	case "2160p", "4k":
		pats = []string{"%2160p%", "%4k%"}
	default:
		pats = []string{"%" + qual + "%"}
	}

	var clauses []string
	var args []any
	for _, p := range pats {
		clauses = append(clauses, fmt.Sprintf("(%s LIKE ? OR %s LIKE ?)", colName, colCap))
		args = append(args, p, p)
	}

	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func collectAvailableLanguages(movies []CanonicalMovie) []string {
	seen := make(map[string]bool)
	var langs []string
	for _, m := range movies {
		for _, v := range m.LanguageVariants {
			if v.Language != "" && !seen[v.Language] {
				seen[v.Language] = true
				langs = append(langs, v.Language)
			}
		}
	}
	return langs
}
