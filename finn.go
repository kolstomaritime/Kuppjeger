package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"crypto/sha256"
	"encoding/hex"
	"unicode"
)

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

var httpClient = &http.Client{Timeout: 40 * time.Second}

// Doc is one listing as FINN describes it inside its search pages.
type Doc struct {
	ID            string
	Heading       string
	Location      string
	URL           string
	Image         string
	Price         float64
	PriceUnit     string
	Timestamp     int64
	TradeType     string
	Year          int
	Mileage       int
	Make          string
	Model         string
	DealerSegment string
	Flags         []string

	// vehicle details (empty when FINN doesn't send them)
	Class     string  // car: registration class (Personbil, Varebil …); boat: boat class
	SalesForm int     // car/caravan: FINN's sales form code
	AdType    int     // boats: 120 used, 121 new, 122 for rent, 77 wanted
	Fuel      string  // car, boat
	Gear      string  // car
	Spec      string  // car: engine/trim text
	CC        int     // MC: engine size
	HP        int     // boat: engine power
	LengthFt  float64 // boat
	MotorType string  // boat: Innenbords / Utenbords
	IDHash    string  // a short fingerprint of the registration or chassis number (same vehicle = same hash)
	Plate     string  // the registration number (or chassis number) itself, when FINN sends it
	Service   string  // service documents mentioned (cars: "Service", …)
}

type rawDoc struct {
	ID           json.RawMessage `json:"id"`
	AdID         json.RawMessage `json:"ad_id"`
	Heading      string          `json:"heading"`
	Location     string          `json:"location"`
	CanonicalURL string          `json:"canonical_url"`
	Image        *struct {
		URL string `json:"url"`
	} `json:"image"`
	Price *struct {
		Amount    float64 `json:"amount"`
		PriceUnit string  `json:"price_unit"`
	} `json:"price"`
	Timestamp     int64    `json:"timestamp"`
	TradeType     string   `json:"trade_type"`
	Year          int      `json:"year"`
	Mileage       int      `json:"mileage"`
	Make          string   `json:"make"`
	Model         string   `json:"model"`
	DealerSegment string   `json:"dealer_segment"`
	Flags         []string `json:"flags"`

	RegClass  json.RawMessage `json:"registration_class"`
	SalesForm json.RawMessage `json:"sales_form"`
	AdType    json.RawMessage `json:"ad_type"`
	Fuel      string          `json:"fuel"`
	MotorFuel string          `json:"motor_fuel"`
	Gear      string          `json:"transmission"`
	Spec      string          `json:"model_specification"`
	Regno     string          `json:"regno"`
	Chassis   string          `json:"chassis_number"`
	BoatClass string          `json:"boat_class"`
	Length    json.RawMessage `json:"length"`
	MotorSize json.RawMessage `json:"motor_size"`
	MotorType string          `json:"motor_type"`
	Volume    json.RawMessage `json:"volume"`
	SvcDocs   []string        `json:"service_documents"`
}

// rawNum reads a number FINN may send as a number or a string.
func rawNum(r json.RawMessage) float64 {
	var f float64
	if json.Unmarshal(r, &f) == nil {
		return f
	}
	var s string
	if json.Unmarshal(r, &s) == nil {
		fmt.Sscan(strings.ReplaceAll(s, ",", "."), &f)
	}
	return f
}

// fingerprint turns a registration or chassis number into a short hash, so the
// same vehicle can be recognised across ads without storing the number itself.
func fingerprint(s string) string {
	s = strings.ToUpper(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s))
	if len(s) < 5 {
		return ""
	}
	h := sha256.Sum256([]byte("kj:" + s))
	return hex.EncodeToString(h[:6])
}

type SearchResult struct {
	Docs       []Doc
	TotalCount int
	Pages      int
}

var scriptJSON = regexp.MustCompile(`(?s)<script[^>]*type="application/json"[^>]*>(.*?)</script>`)

func rawToString(r json.RawMessage) string {
	if len(r) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(r, &n) == nil {
		return n.String()
	}
	return strings.Trim(string(r), `"`)
}

// decodeBlock reads a <script type="application/json"> body, which FINN
// writes either as plain JSON or as base64-encoded JSON.
func decodeBlock(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var v any
	if s[0] == '{' || s[0] == '[' {
		if json.Unmarshal([]byte(s), &v) == nil {
			return v
		}
		return nil
	}
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		b, err := enc.DecodeString(clean)
		if err == nil && json.Unmarshal(b, &v) == nil {
			return v
		}
	}
	return nil
}

// findResults searches a decoded block for the object holding "docs".
func findResults(v any, depth int) map[string]any {
	if depth > 14 {
		return nil
	}
	switch t := v.(type) {
	case map[string]any:
		if docs, ok := t["docs"].([]any); ok && len(docs) > 0 {
			if first, ok := docs[0].(map[string]any); ok {
				if _, ok := first["heading"]; ok {
					return t
				}
			}
		}
		for _, c := range t {
			if r := findResults(c, depth+1); r != nil {
				return r
			}
		}
	case []any:
		for _, c := range t {
			if r := findResults(c, depth+1); r != nil {
				return r
			}
		}
	}
	return nil
}

func parseSearchHTML(html string) (docs []Doc, total, lastPage int, err error) {
	blocks := scriptJSON.FindAllStringSubmatch(html, -1)
	for _, b := range blocks {
		v := decodeBlock(b[1])
		if v == nil {
			continue
		}
		res := findResults(v, 0)
		if res == nil {
			continue
		}
		raw, _ := json.Marshal(res["docs"])
		var rds []rawDoc
		if err := json.Unmarshal(raw, &rds); err != nil {
			continue
		}
		for _, r := range rds {
			d := Doc{
				ID: rawToString(r.ID), Heading: r.Heading, Location: r.Location, URL: r.CanonicalURL,
				Timestamp: r.Timestamp, TradeType: r.TradeType, Year: r.Year, Mileage: r.Mileage,
				Make: r.Make, Model: r.Model, DealerSegment: r.DealerSegment, Flags: r.Flags,
			}
			if d.ID == "" {
				d.ID = rawToString(r.AdID)
			}
			d.Fuel, d.Gear, d.Spec, d.MotorType = orStr(r.Fuel, r.MotorFuel), r.Gear, r.Spec, r.MotorType
			d.SalesForm, d.AdType = int(rawNum(r.SalesForm)), int(rawNum(r.AdType))
			d.CC, d.HP, d.LengthFt = int(rawNum(r.Volume)), int(rawNum(r.MotorSize)), rawNum(r.Length)
			d.Class = r.BoatClass
			if len(r.RegClass) > 0 {
				var rc struct {
					Value string `json:"value"`
				}
				if json.Unmarshal(r.RegClass, &rc) == nil && rc.Value != "" {
					d.Class = rc.Value
				} else {
					var s string
					if json.Unmarshal(r.RegClass, &s) == nil {
						d.Class = s
					}
				}
			}
			if h := fingerprint(r.Chassis); h != "" {
				d.IDHash = h
			} else if h := fingerprint(r.Regno); h != "" {
				d.IDHash = h
			}
			d.Service = strings.Join(r.SvcDocs, ", ")
			d.Plate = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(r.Regno), " ", ""))
			if d.Plate == "" {
				d.Plate = strings.ToUpper(strings.TrimSpace(r.Chassis))
			}
			if r.Image != nil {
				d.Image = r.Image.URL
			}
			if r.Price != nil {
				d.Price = r.Price.Amount
				d.PriceUnit = r.Price.PriceUnit
			}
			if d.URL == "" && d.ID != "" {
				d.URL = "https://www.finn.no/" + d.ID
			}
			if d.ID != "" {
				docs = append(docs, d)
			}
		}
		if md, ok := res["metadata"].(map[string]any); ok {
			if rs, ok := md["result_size"].(map[string]any); ok {
				if n, ok := rs["match_count"].(float64); ok {
					total = int(n)
				}
			}
			if pg, ok := md["paging"].(map[string]any); ok {
				if n, ok := pg["last"].(float64); ok {
					lastPage = int(n)
				}
			}
		}
		return docs, total, lastPage, nil
	}
	if len(blocks) == 0 {
		return nil, 0, 0, errors.New("the page had no search data (FINN may have changed its layout, or this is not a search page)")
	}
	return nil, 0, 0, nil // a valid search page with zero results
}

func fetchPage(u string) (string, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "nb-NO,nb;q=0.9,no;q=0.8,en;q=0.6")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 15<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("FINN answered %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	return string(body), nil
}

// NormalizeSearchURL checks that a URL is a FINN search and removes paging.
func NormalizeSearchURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "http") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	host := strings.ToLower(u.Host)
	if host != "www.finn.no" && host != "finn.no" {
		return "", errors.New("the address must be a finn.no search")
	}
	u.Host = "www.finn.no"
	u.Scheme = "https"
	q := u.Query()
	q.Del("page")
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String(), nil
}

// QuickURL builds a search address from a market and keywords.
func QuickURL(market, keywords string) string {
	path := map[string]string{
		"torget": "/recommerce/forsale/search",
		"car":    "/mobility/search/car",
		"boat":   "/mobility/search/boat",
		"mc":     "/mobility/search/mc",
	}[market]
	if path == "" {
		path = "/recommerce/forsale/search"
	}
	q := url.Values{}
	if strings.TrimSpace(keywords) != "" {
		q.Set("q", strings.TrimSpace(keywords))
	}
	q.Set("sort", "PUBLISHED_DESC")
	return "https://www.finn.no" + path + "?" + q.Encode()
}

// RunSearch fetches up to maxPages pages of a search.
func RunSearch(searchURL string, maxPages int, pause time.Duration) (*SearchResult, error) {
	if maxPages < 1 {
		maxPages = 1
	}
	res := &SearchResult{}
	seen := map[string]bool{}
	for page := 1; page <= maxPages; page++ {
		u, _ := url.Parse(searchURL)
		q := u.Query()
		if page > 1 {
			q.Set("page", fmt.Sprint(page))
		}
		u.RawQuery = q.Encode()
		html, err := fetchPage(u.String())
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		docs, total, last, err := parseSearchHTML(html)
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		if page == 1 {
			res.TotalCount = total
		}
		res.Pages = page
		for _, d := range docs {
			if !seen[d.ID] {
				seen[d.ID] = true
				res.Docs = append(res.Docs, d)
			}
		}
		if len(docs) == 0 || (last > 0 && page >= last) {
			break
		}
		time.Sleep(pause)
	}
	return res, nil
}

// orStr gives s, or d when s is empty.
func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
