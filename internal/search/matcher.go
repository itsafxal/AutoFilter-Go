package search

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ReleaseMetadata contains structured metadata extracted from a media filename.
type ReleaseMetadata struct {
	RawFileName     string
	CleanTitle      string   // Human-readable title: e.g. "Vikram", "Vikram Vedha", "Hargadimaju"
	NormalizedTitle string   // Lowercase clean title: e.g. "vikram", "vikram vedha"
	CompactTitle    string   // Compact title without spaces/punctuation: e.g. "jailer2", "iamgame"
	TitleTokens     []string // Meaningful tokens of the title
	Year            int      // 4-digit release year (0 if not found)
	Season          int      // Season number (0 if not found)
	Episode         int      // Episode number (0 if not found)
	EpisodeTitle    string   // Episode title if applicable
	ChannelTag      string   // Uploader/Channel tag if identified
	Languages       []string
	Qualities       []string
}

var (
	// Strip file extensions
	reMediaExt = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|webm|flv|mov|m4v|3gp|zip|rar|tar|gz|7z)$`)

	// Leading brackets: [CinemaCourt], (TamilRockers), {TG}, etc.
	reLeadingBracket = regexp.MustCompile(`^(\[|\(|\{|【)([^\]\)\}】]+)(\]|\)|\}|】)\s*`)

	// Trailing brackets: [CinemaCourt], [TG], etc.
	reTrailingBracket = regexp.MustCompile(`\s*(\[|\(|\{|【)([^\]\)\}】]+)(\]|\)|\}|】)$`)

	// Leading handles: @CinemaCourt
	reLeadingHandle = regexp.MustCompile(`^@[a-zA-Z0-9_]+\s*[-_:]?\s*`)

	// Leading URL or domain: www.cinemacourt.com, cinemacourt.me, 1tamilmv.cz
	reLeadingDomain = regexp.MustCompile(`(?i)^(?:https?://\S+|www\.\S+|t\.me/\S+|[a-zA-Z0-9_-]+\.(com|net|org|in|cz|is|lat|to|me|cc|co|club|shop|tube|site|top|vip|link|info|biz|tv|io))\s*[-_:~|]?\s*`)

	// Delimiter separator in the first 35 chars: "CinemaCourt - Vikram" or "CinemaCourt | Vikram"
	reDelimiterPrefix = regexp.MustCompile(`^([a-zA-Z0-9\s._@]+?)\s*[-|:~]\s*(.+)$`)

	// Trailing handle or tag: "-@MNTG", "- @CinemaCourt", etc.
	reTrailingHandle = regexp.MustCompile(`(?i)\s*[-_–|:~]?\s*@[a-zA-Z0-9_]+\s*$`)

	// Season and Episode patterns
	reSeasonAndEpisode = regexp.MustCompile(`(?i)\b(?:s|season)[\s._-]*(\d{1,2})[\s._-]*(?:e|ep|episode)[\s._-]*(\d{1,2})\b`)
	reSeasonOnly       = regexp.MustCompile(`(?i)\b(?:s|season)[\s._-]*(\d{1,2})\b`)
	reEpisodeOnly      = regexp.MustCompile(`(?i)\b(?:e|ep|episode)[\s._-]*(\d{1,2})\b`)

	// 4-digit year: (19xx or 20xx)
	reYearPattern = regexp.MustCompile(`\b(19\d\d|20\d\d)\b`)

	// Quality & resolution tags
	reQualityPattern = regexp.MustCompile(`(?i)\b(1080p|720p|480p|360p|2160p|4k|576p|hdr|webrip|web-dl|web|bluray|hdrip|dvdrip|brrip|x264|x265|hevc|h264|h265|avc|10bit|remux|bdrip|esub|esubs|msub|sub|subtitle|aac\d*(\.\d+)?|ddp5\.1|dd5\.1|ac3|atmos)\b`)

	// Language tags
	reLanguagePattern = regexp.MustCompile(`(?i)\b(malayalam|tamil|hindi|telugu|kannada|english|bengali|marathi|multi|dual[\s._-]*audio|dubbed|mal|tam|hin|tel|kan|eng)\b`)
)

var knownChannelKeywords = map[string]struct{}{
	"cinemacourt": {}, "cinemacourts": {}, "cinemacourtz": {}, "cinema_court": {},
	"tamilrockers": {}, "1tamilmv": {}, "tamilmv": {}, "tamilblasters": {},
	"tamildbox": {}, "isaimini": {}, "kuttymovies": {}, "tamilyogi": {},
	"bollyflix": {}, "mallumv": {}, "malayalamrockers": {}, "dvdplay": {},
	"sargamify": {}, "tgxcyberbot": {}, "cyberbot": {}, "mytgbotz": {},
	"autofilter": {}, "autofiltergo": {}, "autofilter-go": {},
	"mntg": {}, "mnt": {}, "tg": {}, "tgx": {}, "channel": {}, "media": {}, "studios": {},
	"official": {}, "group": {}, "team": {}, "bot": {},
}

// releaseEditionTokens are non-title edition/source/streaming release tags that may appear
// inside filenames without changing the underlying movie identity.
var releaseEditionTokens = map[string]struct{}{
	"uncut": {}, "extended": {}, "unrated": {}, "remastered": {}, "imax": {},
	"directors": {}, "director": {}, "theatrical": {}, "edition": {}, "cut": {},
	"proper": {}, "repack": {}, "predvd": {}, "hdcam": {}, "hdts": {},
	"telesync": {}, "camrip": {}, "cam": {}, "hdr10": {}, "dolby": {},
	"atmos": {}, "vision": {}, "dv": {}, "amzn": {}, "dsnp": {}, "nf": {},
	"zee5": {}, "sonyliv": {}, "hotstar": {}, "aha": {}, "sunnxt": {},
	"simplysouth": {}, "manoramamax": {}, "jio": {}, "uhd": {}, "hq": {},
	"hqrip": {}, "webdl": {}, "hdrip": {}, "dvdscr": {}, "hd": {},
}

// isChannelPrefixWord checks whether a token looks like an uploader/channel name,
// provided it is NOT present in the user query.
func isChannelPrefixWord(token string, queryTokens []string) bool {
	tok := strings.ToLower(strings.TrimSpace(token))
	if tok == "" {
		return false
	}

	// Never strip words that the user explicitly searched for!
	for _, qt := range queryTokens {
		if strings.ToLower(qt) == tok {
			return false
		}
	}

	if strings.HasPrefix(tok, "@") {
		return true
	}

	if _, ok := knownChannelKeywords[tok]; ok {
		return true
	}

	if strings.HasPrefix(tok, "cinema") && (strings.HasSuffix(tok, "court") || strings.HasSuffix(tok, "hub") || strings.HasSuffix(tok, "world") || strings.HasSuffix(tok, "flix")) {
		return true
	}

	if strings.HasSuffix(tok, "rockers") || strings.HasSuffix(tok, "blasters") || strings.HasSuffix(tok, "yogi") || strings.HasSuffix(tok, "flix") {
		return true
	}

	return false
}

// normalizeSequelToken maps roman numerals and numbers for movie sequels.
func normalizeSequelToken(tok string) string {
	switch strings.ToLower(tok) {
	case "i", "1", "part1", "chapter1":
		return "1"
	case "ii", "2", "part2", "chapter2":
		return "2"
	case "iii", "3", "part3", "chapter3":
		return "3"
	case "iv", "4", "part4", "chapter4":
		return "4"
	case "v", "5", "part5", "chapter5":
		return "5"
	case "vi", "6", "part6", "chapter6":
		return "6"
	default:
		return tok
	}
}

var reSequelFillers = regexp.MustCompile(`(?i)(chapter|part|volume|vol|season)`)

func stripSequelTerms(compact string) string {
	return reSequelFillers.ReplaceAllString(compact, "")
}

func extractSequelNumber(tokens []string) string {
	for _, tok := range tokens {
		if reYearPattern.MatchString(tok) {
			continue
		}
		norm := normalizeSequelToken(tok)
		if norm == "1" || norm == "2" || norm == "3" || norm == "4" || norm == "5" || norm == "6" {
			return norm
		}
	}
	return ""
}

// ParseRelease parses a raw media filename into structured ReleaseMetadata,
// intelligently identifying channel tags, movie title, year, season, episode, etc.
func ParseRelease(filename string, userQuery string) ReleaseMetadata {
	meta := ReleaseMetadata{RawFileName: filename}
	if strings.TrimSpace(filename) == "" {
		return meta
	}

	s := reMediaExt.ReplaceAllString(filename, "")

	var queryTokens []string
	if userQuery != "" {
		intent := ParseQueryIntent(userQuery)
		qTitle := intent.CleanTitle
		if qTitle == "" {
			qTitle = userQuery
		}
		qNorm := NormalizeText(qTitle)
		queryTokens = strings.Fields(qNorm)
	}

	// 1. Strip leading bracketed tags: [CinemaCourt], (TamilRockers), etc.
	for {
		m := reLeadingBracket.FindStringSubmatch(s)
		if len(m) < 3 {
			break
		}
		inner := strings.TrimSpace(m[2])
		// Check if it's a 4-digit year like [2022]
		if reYearPattern.MatchString(inner) {
			break
		}
		// Check if it's a quality tag like [1080p]
		if reQualityPattern.MatchString(inner) {
			meta.Qualities = append(meta.Qualities, inner)
			s = s[len(m[0]):]
			continue
		}
		meta.ChannelTag = inner
		s = s[len(m[0]):]
	}

	// 2. Strip leading URLs or domain prefixes: www.cinemacourt.com -
	if m := reLeadingDomain.FindStringSubmatch(s); len(m) > 0 {
		meta.ChannelTag = strings.TrimSpace(m[0])
		s = s[len(m[0]):]
	}

	// 3. Strip leading @handles: @CinemaCourt
	if m := reLeadingHandle.FindStringSubmatch(s); len(m) > 0 {
		meta.ChannelTag = strings.TrimSpace(m[0])
		s = s[len(m[0]):]
	}

	// 3b. Strip trailing @channel handles: e.g. "The Early Spring S01E12 480p -@MNTG"
	if loc := reTrailingHandle.FindStringIndex(s); loc != nil {
		meta.ChannelTag = strings.TrimSpace(s[loc[0]:loc[1]])
		s = strings.TrimRight(s[:loc[0]], " -_–|:~")
	}

	// 4. Check for delimiter channel prefix: e.g. "CinemaCourt - Vikram" or "@CinemaCourt - Vikram"
	if len(s) > 3 {
		checkPrefix := s
		if len(checkPrefix) > 40 {
			checkPrefix = checkPrefix[:40]
		}
		if m := reDelimiterPrefix.FindStringSubmatch(checkPrefix); len(m) == 3 {
			prefix := strings.TrimSpace(m[1])
			cleanPrefix := strings.ToLower(rePunctuation.ReplaceAllString(prefix, ""))

			// A prefix before a delimiter is ONLY a channel tag if it matches known channel patterns
			// and does NOT contain any search tokens.
			hasQueryWord := false
			for _, qt := range queryTokens {
				if len(qt) >= 2 && strings.Contains(cleanPrefix, strings.ToLower(qt)) {
					hasQueryWord = true
					break
				}
			}

			if !hasQueryWord && (isChannelPrefixWord(cleanPrefix, queryTokens) || strings.HasPrefix(prefix, "@")) {
				meta.ChannelTag = prefix
				s = s[len(prefix):]
				s = strings.TrimLeft(s, " -|:~_")
			}
		}
	}

	// 5. Detect Season / Episode
	var titlePart string
	if loc := reSeasonAndEpisode.FindStringSubmatchIndex(s); loc != nil {
		sNum, _ := strconv.Atoi(s[loc[2]:loc[3]])
		eNum, _ := strconv.Atoi(s[loc[4]:loc[5]])
		meta.Season = sNum
		meta.Episode = eNum
		titlePart = strings.TrimSpace(s[:loc[0]])
		afterPart := strings.TrimSpace(s[loc[1]:])
		// Episode title is after season/ep (before quality/year)
		if qLoc := reQualityPattern.FindStringIndex(afterPart); qLoc != nil {
			meta.EpisodeTitle = strings.TrimSpace(afterPart[:qLoc[0]])
		} else {
			meta.EpisodeTitle = afterPart
		}
	} else if loc := reSeasonOnly.FindStringSubmatchIndex(s); loc != nil {
		sNum, _ := strconv.Atoi(s[loc[2]:loc[3]])
		meta.Season = sNum
		titlePart = strings.TrimSpace(s[:loc[0]])
	} else if loc := reEpisodeOnly.FindStringSubmatchIndex(s); loc != nil {
		eNum, _ := strconv.Atoi(s[loc[2]:loc[3]])
		meta.Episode = eNum
		titlePart = strings.TrimSpace(s[:loc[0]])
	}

	// 6. Detect Year (if titlePart not already isolated by season/ep)
	if titlePart == "" {
		if loc := reYearPattern.FindStringIndex(s); loc != nil {
			yNum, _ := strconv.Atoi(s[loc[0]:loc[1]])
			meta.Year = yNum
			titlePart = strings.TrimSpace(s[:loc[0]])
		}
	} else {
		// Also record year if present in remaining string
		if m := reYearPattern.FindStringSubmatch(s); len(m) > 1 {
			meta.Year, _ = strconv.Atoi(m[1])
		}
	}

	// 7. If no season/ep or year, detect first Quality or Language marker
	if titlePart == "" {
		qIdx := -1
		if loc := reQualityPattern.FindStringIndex(s); loc != nil {
			qIdx = loc[0]
		}
		lIdx := -1
		if loc := reLanguagePattern.FindStringIndex(s); loc != nil {
			lIdx = loc[0]
		}

		firstCut := -1
		if qIdx >= 0 && lIdx >= 0 {
			if qIdx < lIdx {
				firstCut = qIdx
			} else {
				firstCut = lIdx
			}
		} else if qIdx >= 0 {
			firstCut = qIdx
		} else if lIdx >= 0 {
			firstCut = lIdx
		}

		if firstCut > 0 {
			titlePart = strings.TrimSpace(s[:firstCut])
		} else {
			titlePart = strings.TrimSpace(s)
		}
	}

	// 8. Clean titlePart: remove punctuation, trailing brackets/hyphens
	titlePart = strings.TrimRight(titlePart, " .-_:[(<{")
	titlePart = strings.TrimLeft(titlePart, " .-_:[(<{")

	// 9. Check for unbracketed Channel / Group prefix at start of title:
	// e.g. "Cinemacourt Vikram" or "Cinema Court Vikram"
	words := strings.Fields(titlePart)
	if len(words) >= 2 {
		firstWord := words[0]
		cleanFirst := strings.ToLower(rePunctuation.ReplaceAllString(firstWord, ""))
		if isChannelPrefixWord(cleanFirst, queryTokens) {
			meta.ChannelTag = firstWord
			words = words[1:]
			titlePart = strings.Join(words, " ")
		} else if len(words) >= 3 {
			// Check two-word channel prefix: "Cinema Court Vikram"
			twoWords := cleanFirst + " " + strings.ToLower(rePunctuation.ReplaceAllString(words[1], ""))
			if twoWords == "cinema court" {
				meta.ChannelTag = words[0] + " " + words[1]
				words = words[2:]
				titlePart = strings.Join(words, " ")
			}
		}
	}

	// 10. Clean up Title: replace dots and underscores with spaces for CleanTitle
	// 10. Clean up Title: replace dots and underscores with spaces, split camelCase and numbers
	cleanTitle := strings.ReplaceAll(titlePart, ".", " ")
	cleanTitle = strings.ReplaceAll(cleanTitle, "_", " ")
	cleanTitle = SplitCamelCaseAndNumbers(cleanTitle)
	cleanTitle = strings.TrimSpace(reWhitespace.ReplaceAllString(cleanTitle, " "))
	meta.CleanTitle = cleanTitle
	meta.NormalizedTitle = NormalizeText(cleanTitle)
	meta.CompactTitle = NormalizeCompact(cleanTitle)
	if meta.CompactTitle == "" {
		meta.CompactTitle = NormalizeCompact(filename)
	}

	// Extract meaningful tokens of title
	meta.TitleTokens = ExtractMeaningfulTokens(meta.NormalizedTitle)
	if len(meta.TitleTokens) == 0 && meta.NormalizedTitle != "" {
		meta.TitleTokens = strings.Fields(meta.NormalizedTitle)
	}

	return meta
}

// MatchMovie performs intelligent, strict matching between a user search query and ReleaseMetadata.
// Returns whether it strictly matches, along with a similarity score [0.0, 1.0].
func MatchMovie(userQuery string, rel ReleaseMetadata) (bool, float64) {
	intent := ParseQueryIntent(userQuery)
	effectiveQuery := intent.CleanTitle
	if effectiveQuery == "" {
		effectiveQuery = userQuery
	}

	normQuery := NormalizeText(effectiveQuery)
	if normQuery == "" {
		return false, 0.0
	}

	splitQuery := SplitCamelCaseAndNumbers(effectiveQuery)
	normSplitQuery := NormalizeText(splitQuery)
	qCompact := NormalizeCompact(effectiveQuery)

	relCompact := rel.CompactTitle
	if relCompact == "" {
		relCompact = NormalizeCompact(rel.CleanTitle)
	}
	if relCompact == "" {
		relCompact = NormalizeCompact(rel.RawFileName)
	}

	// 1. Extract query year if user specified one (e.g. "Vikram 2022")
	var qYear int
	if intent.Year > 0 {
		qYear = intent.Year
	} else if m := reYearPattern.FindStringSubmatch(userQuery); len(m) > 1 {
		qYear, _ = strconv.Atoi(m[1])
	}

	// 2. Extract query season if user specified one (e.g. "Hargadimaju S3")
	var qSeason int
	if intent.Season > 0 {
		qSeason = intent.Season
	} else if m := reSeasonOnly.FindStringSubmatch(userQuery); len(m) > 1 {
		qSeason, _ = strconv.Atoi(m[1])
	}

	// 3. Extract query episode if user specified one (e.g. "Episode 6")
	var qEpisode int
	if intent.Episode > 0 {
		qEpisode = intent.Episode
	} else if m := reEpisodeOnly.FindStringSubmatch(userQuery); len(m) > 1 {
		qEpisode, _ = strconv.Atoi(m[1])
	}

	// RULE 1: Year Mismatch
	if qYear > 0 && rel.Year > 0 && qYear != rel.Year {
		return false, 0.0
	}

	// RULE 2: Season / Episode Mismatch
	if qSeason > 0 && rel.Season > 0 && qSeason != rel.Season {
		return false, 0.0
	}
	if qEpisode > 0 && rel.Episode > 0 && qEpisode != rel.Episode {
		return false, 0.0
	}

	// Sequel Analysis
	cleanQueryText := normSplitQuery
	if qYear > 0 {
		cleanQueryText = strings.ReplaceAll(cleanQueryText, strconv.Itoa(qYear), " ")
	}
	if qSeason > 0 {
		cleanQueryText = reSeasonOnly.ReplaceAllString(cleanQueryText, " ")
		cleanQueryText = strings.ReplaceAll(cleanQueryText, "s"+strconv.Itoa(qSeason), " ")
		cleanQueryText = strings.ReplaceAll(cleanQueryText, "season "+strconv.Itoa(qSeason), " ")
	}
	if qEpisode > 0 {
		cleanQueryText = reEpisodeOnly.ReplaceAllString(cleanQueryText, " ")
		cleanQueryText = strings.ReplaceAll(cleanQueryText, "e"+strconv.Itoa(qEpisode), " ")
		cleanQueryText = strings.ReplaceAll(cleanQueryText, "ep "+strconv.Itoa(qEpisode), " ")
	}

	cleanQueryText = CollapseAcronyms(cleanQueryText)

	qTokens := ExtractMeaningfulTokens(cleanQueryText)
	if len(qTokens) == 0 {
		qTokens = strings.Fields(cleanQueryText)
	}

	qSequel := extractSequelNumber(qTokens)
	relSequel := extractSequelNumber(rel.TitleTokens)

	// STRICT SEQUEL RULE (for movies):
	// If both query and release specify a sequel number, they must match exactly (e.g. "Jailer 2" cannot match "Jailer 3")
	if qSeason == 0 && qEpisode == 0 && rel.Season == 0 && rel.Episode == 0 {
		if qSequel != "" && relSequel != "" && qSequel != relSequel {
			return false, 0.0
		}
		// If query explicitly specifies a sequel number, reject releases that have no sequel
		if qSequel != "" && relSequel == "" && len(rel.TitleTokens) <= len(qTokens) {
			return false, 0.0
		}
	}

	// LAYER 1: Exact Original Title Match
	if strings.EqualFold(strings.TrimSpace(userQuery), strings.TrimSpace(rel.CleanTitle)) ||
		strings.EqualFold(strings.TrimSpace(userQuery), strings.TrimSpace(rel.RawFileName)) {
		return true, 1.0
	}

	// LAYER 2: Standard Normalized Exact Match
	if normQuery == rel.NormalizedTitle || normSplitQuery == rel.NormalizedTitle {
		return true, 1.0
	}

	// LAYER 3: Compact Normalized Match (e.g. "Jailer2" == "Jailer 2", "IAmGame" == "I Am Game")
	if qCompact != "" && relCompact != "" && qCompact == relCompact {
		return true, 0.99
	}

	// LAYER 3b: Compact Sequel Normalization (e.g. "KGF 2" / "KGF2" == "KGF Chapter 2")
	if qCompact != "" && relCompact != "" {
		if stripSequelTerms(qCompact) == stripSequelTerms(relCompact) {
			return true, 0.98
		}
	}

	// RULE 3: TV Show vs Episode Title Check
	// If the file is a TV series episode (e.g. "Hargadimaju Season 3 Episode 6 Vikram Thilak"),
	// the search MUST match the TV show's title ("Hargadimaju"), not just an episode name or character name.
	if rel.Season > 0 || rel.Episode > 0 {
		showMatched := false
		for _, qt := range qTokens {
			for _, tt := range rel.TitleTokens {
				if qt == tt || (len(qt) >= 4 && len(tt) >= 4 && LevenshteinDistance(qt, tt) <= 1) {
					showMatched = true
					break
				}
			}
			if showMatched {
				break
			}
		}
		if !showMatched {
			return false, 0.0
		}
	}

	// LAYER 4: Token-Based Matching
	matchedTitleIndices := make(map[int]struct{})
	for _, qt := range qTokens {
		qNormTok := normalizeSequelToken(qt)
		found := false
		for i, tt := range rel.TitleTokens {
			tNormTok := normalizeSequelToken(tt)
			if qNormTok == tNormTok {
				matchedTitleIndices[i] = struct{}{}
				found = true
				break
			}
			// Acronym equivalence (e.g. "k g f" <-> "kgf")
			if CollapseAcronyms(qNormTok) == CollapseAcronyms(tNormTok) {
				matchedTitleIndices[i] = struct{}{}
				found = true
				break
			}
			// Phonetic equivalence for transliterated variants >= 5 chars (e.g. Dhrishyam <-> Drishyam)
			if len(qt) >= 5 && len(tt) >= 5 && PhoneticKey(qt) == PhoneticKey(tt) {
				matchedTitleIndices[i] = struct{}{}
				found = true
				break
			}
			// Minor spelling mistake tolerance for words >= 4 characters
			if len(qt) >= 4 && len(tt) >= 4 {
				maxDist := 1
				if len(qt) >= 7 && len(tt) >= 7 {
					maxDist = 2
				}
				if LevenshteinDistance(qt, tt) <= maxDist {
					matchedTitleIndices[i] = struct{}{}
					found = true
					break
				}
			}
		}
		if !found {
			// Query token not found in title
			// Fallback check: if token is substring of compact title
			if len(qt) >= 3 && strings.Contains(relCompact, qt) {
				continue
			}
			// Try controlled fuzzy matching before rejecting completely
			sim := ComputeSimilarity(userQuery, rel.CleanTitle)
			if sim >= 0.88 && (qYear == 0 || rel.Year == 0 || qYear == rel.Year) &&
				(qSequel == "" || relSequel == "" || qSequel == relSequel) {
				return true, sim * 0.90
			}
			return false, 0.0
		}
	}

	// RULE 5: Strict Check for Extra Substantive Title Tokens (Reject Different Movies)
	// Example: Query is "Vikram", file is "Vikram Vedha".
	// The extra word "vedha" is a substantive movie title word, meaning it's a DIFFERENT movie!
	var extraSubstantiveWords []string
	for i, tt := range rel.TitleTokens {
		if _, matched := matchedTitleIndices[i]; matched {
			continue
		}
		tok := strings.ToLower(tt)
		// Stopwords are allowed
		if _, isStop := genericStopwords[tok]; isStop {
			continue
		}
		// Edition/streaming/source release tokens do not identify a different movie
		if _, isRelease := releaseEditionTokens[tok]; isRelease {
			continue
		}
		// Sequel numbers: if query didn't specify sequel, allowed as franchise match
		normSeq := normalizeSequelToken(tok)
		if normSeq == "1" || normSeq == "2" || normSeq == "3" || normSeq == "4" || normSeq == "5" || normSeq == "6" {
			continue
		}
		// Any other substantive word is a distinct title word!
		extraSubstantiveWords = append(extraSubstantiveWords, tt)
	}

	if len(extraSubstantiveWords) > 0 {
		return false, 0.0
	}

	// Scoring:
	// Exact match with no extra tokens: 1.0
	// Franchise match (e.g. user searched "KGF" and matched "KGF Chapter 2"): 0.95
	if len(rel.TitleTokens) == len(matchedTitleIndices) {
		return true, 1.0
	}
	return true, 0.95
}

func matchCaptionRelease(query, rawCaption string, matcherFn func(string, ReleaseMetadata) (bool, float64)) (bool, float64) {
	trimmed := strings.TrimSpace(rawCaption)
	if trimmed == "" {
		return false, 0.0
	}
	if extracted := strings.TrimSpace(ExtractQueryTitle(trimmed)); extracted != "" && extracted != trimmed {
		if ok, sc := matcherFn(query, ParseRelease(extracted, query)); ok {
			return true, sc
		}
	}
	return matcherFn(query, ParseRelease(trimmed, query))
}

// FilterAndRankStrict takes raw candidate files and returns only strictly matching files,
// ordered by score descending, then date_saved descending.
func FilterAndRankStrict(query string, records []MediaFile) []MediaFile {
	if len(records) == 0 {
		return nil
	}

	type scoredItem struct {
		file  MediaFile
		score float64
	}

	var matched []scoredItem
	for _, r := range records {
		rel := ParseRelease(r.FileName, query)
		isMatch, score := MatchMovie(query, rel)
		if !isMatch && strings.TrimSpace(r.Caption) != "" {
			capMatch, capScore := matchCaptionRelease(query, r.Caption, MatchMovie)
			if capMatch {
				isMatch = true
				score = capScore - 0.05
				if score < 0.1 {
					score = 0.1
				}
			}
		}
		if isMatch {
			matched = append(matched, scoredItem{file: r, score: score})
		}
	}

	if len(matched) == 0 {
		return nil
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		return matched[i].file.DateSaved.After(matched[j].file.DateSaved)
	})

	result := make([]MediaFile, len(matched))
	for i, m := range matched {
		result[i] = m.file
	}
	return result
}

// MatchMovieSoft provides Tier-2 matching when strict MatchMovie yields 0 files.
// It still enforces sequel isolation, year compatibility, and rejects prefix-fused different titles
// (e.g. "Vikram" still rejects "Vikramadithyan"), while allowing subtitle or metadata additions
// (e.g. "Kantara" -> "Kantara A Legend", "Pushpa" -> "Pushpa The Rise", actor/uploader tags).
func MatchMovieSoft(userQuery string, rel ReleaseMetadata) (bool, float64) {
	if matched, score := MatchMovie(userQuery, rel); matched {
		return true, score
	}

	intent := ParseQueryIntent(userQuery)
	qTitle := intent.CleanTitle
	if qTitle == "" {
		qTitle = userQuery
	}

	qNorm := NormalizeText(SplitCamelCaseAndNumbers(qTitle))
	if qNorm == "" {
		qNorm = NormalizeText(userQuery)
	}
	if qNorm == "" {
		return false, 0.0
	}

	qTokens := ExtractMeaningfulTokens(qNorm)
	if len(qTokens) == 0 {
		qTokens = strings.Fields(qNorm)
	}
	if len(qTokens) == 0 || len(rel.TitleTokens) == 0 {
		return false, 0.0
	}

	qCompact := stripSequelTerms(NormalizeCompact(qTitle))
	relCompact := stripSequelTerms(rel.CompactTitle)

	// Guard year compatibility
	qYear := intent.Year
	if qYear != 0 && rel.Year != 0 && qYear != rel.Year {
		return false, 0.0
	}

	// Guard sequel isolation
	qSequel := extractSequelNumber(qTokens)
	if qSequel == "" {
		qSequel = extractSequelNumber(strings.Fields(qNorm))
	}
	relSequel := extractSequelNumber(rel.TitleTokens)
	if relSequel != "" && qSequel != "" && relSequel != qSequel {
		return false, 0.0
	}
	if qSequel != "" && relSequel == "" {
		if qCompact == "" || relCompact == "" || !strings.Contains(relCompact, qCompact) {
			return false, 0.0
		}
	}

	// Every meaningful query token must appear cleanly in title tokens (whole token / phonetic / typo, NOT partial compound fusion)
	matchedCount := 0
	for _, qt := range qTokens {
		if len(qTokens) > 1 && normalizeSequelToken(qt) != "" {
			if normalizeSequelToken(qt) == relSequel {
				matchedCount++
				continue
			}
		}
		found := false
		for _, tt := range rel.TitleTokens {
			if qt == tt || normalizeSequelToken(qt) != "" && normalizeSequelToken(qt) == normalizeSequelToken(tt) {
				found = true
				break
			}
			if len(qt) >= 5 && len(tt) >= 5 && PhoneticKey(qt) == PhoneticKey(tt) {
				found = true
				break
			}
			if len(qt) >= 4 && len(tt) >= 4 && LevenshteinDistance(qt, tt) <= 1 {
				found = true
				break
			}
		}
		if !found {
			return false, 0.0
		}
		matchedCount++
	}

	if matchedCount == 0 {
		return false, 0.0
	}

	// Score by how closely title tokens cover the candidate title (fewer extra words -> higher score)
	coverage := float64(matchedCount) / float64(len(rel.TitleTokens))
	score := 0.65 + coverage*0.23
	if score > 0.88 {
		score = 0.88
	}
	return true, score
}

// FilterAndRankSoft performs Tier-2 subtitle/metadata-tolerant ranking across candidates.
func FilterAndRankSoft(query string, records []MediaFile) []MediaFile {
	if len(records) == 0 {
		return nil
	}

	type scoredItem struct {
		file  MediaFile
		score float64
	}
	var matched []scoredItem
	for _, r := range records {
		rel := ParseRelease(r.FileName, query)
		isMatch, score := MatchMovieSoft(query, rel)
		if !isMatch && strings.TrimSpace(r.Caption) != "" {
			if capMatch, capScore := matchCaptionRelease(query, r.Caption, MatchMovieSoft); capMatch {
				isMatch = true
				score = capScore - 0.05
				if score < 0.1 {
					score = 0.1
				}
			}
		}
		if isMatch {
			matched = append(matched, scoredItem{file: r, score: score})
		}
	}
	if len(matched) == 0 {
		return nil
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		return matched[i].file.DateSaved.After(matched[j].file.DateSaved)
	})

	out := make([]MediaFile, len(matched))
	for i, m := range matched {
		out[i] = m.file
	}
	return out
}
