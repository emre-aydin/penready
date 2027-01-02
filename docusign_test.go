//go:build docusign

package penready

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type docuSignClient struct {
	httpClient *http.Client
	baseURL    string
	accountID  string
	token      string
}

var (
	dsOnce   sync.Once
	dsClient *docuSignClient
	dsErr    error
)

func newDocuSignClient(t *testing.T) *docuSignClient {
	t.Helper()
	dsOnce.Do(func() {
		dsClient, dsErr = connectDocuSign(context.Background())
	})
	if dsErr != nil {
		t.Fatalf("docusign auth: %v", dsErr)
	}
	return dsClient
}

func connectDocuSign(ctx context.Context) (*docuSignClient, error) {
	integrationKey := strings.TrimSpace(os.Getenv("DOCUSIGN_INTEGRATION_KEY"))
	userID := strings.TrimSpace(os.Getenv("DOCUSIGN_USER_ID"))
	accountID := strings.TrimSpace(os.Getenv("DOCUSIGN_ACCOUNT_ID"))
	rawKey := strings.TrimSpace(os.Getenv("DOCUSIGN_PRIVATE_KEY"))
	var missing []string
	for name, val := range map[string]string{
		"DOCUSIGN_INTEGRATION_KEY": integrationKey,
		"DOCUSIGN_USER_ID":         userID,
		"DOCUSIGN_ACCOUNT_ID":      accountID,
		"DOCUSIGN_PRIVATE_KEY":     rawKey,
	} {
		if val == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	authHost := strings.TrimSpace(os.Getenv("DOCUSIGN_AUTH_HOST"))
	if authHost == "" {
		authHost = "account-d.docusign.com"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("DOCUSIGN_BASE_URL")), "/")
	if baseURL == "" {
		baseURL = "https://demo.docusign.net"
	}

	privKey, err := parseRSAPrivateKey(rawKey)
	if err != nil {
		return nil, fmt.Errorf("parse DOCUSIGN_PRIVATE_KEY: %w", err)
	}
	assertion, err := signDocuSignJWT(privKey, integrationKey, userID, authHost)
	if err != nil {
		return nil, fmt.Errorf("sign JWT: %w", err)
	}

	httpClient := &http.Client{Timeout: 30 * time.Second}
	token, err := exchangeDocuSignJWT(ctx, httpClient, authHost, integrationKey, assertion)
	if err != nil {
		return nil, err
	}
	return &docuSignClient{
		httpClient: httpClient,
		baseURL:    baseURL,
		accountID:  accountID,
		token:      token,
	}, nil
}

func parseRSAPrivateKey(raw string) (*rsa.PrivateKey, error) {
	if !strings.Contains(raw, "\n") && strings.Contains(raw, `\n`) {
		raw = strings.ReplaceAll(raw, `\n`, "\n")
	}
	block, _ := pem.Decode([]byte(raw))
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#1 or PKCS#8 private key: %w", err)
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("private key is %T, want *rsa.PrivateKey", parsed)
	}
	return rsaKey, nil
}

func signDocuSignJWT(key *rsa.PrivateKey, integrationKey, userID, authHost string) (string, error) {
	now := time.Now().Unix()
	header, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
	})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"iss":   integrationKey,
		"sub":   userID,
		"aud":   authHost,
		"iat":   now,
		"exp":   now + 600,
		"scope": "signature impersonation",
	})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + enc.EncodeToString(sig), nil
}

func exchangeDocuSignJWT(ctx context.Context, httpClient *http.Client, authHost, integrationKey, assertion string) (string, error) {
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	tokenURL := "https://" + authHost + "/oauth/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		if bytes.Contains(body, []byte("consent_required")) {
			return "", fmt.Errorf("oauth token %s: %s (grant one-time consent at https://%s/oauth/auth?response_type=code&scope=signature%%20impersonation&client_id=%s&redirect_uri=https://developers.docusign.com)",
				resp.Status, strings.TrimSpace(string(body)), authHost, integrationKey)
		}
		return "", fmt.Errorf("oauth token %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if out.AccessToken == "" {
		return "", errors.New("empty access_token in response")
	}
	return out.AccessToken, nil
}

func (c *docuSignClient) do(ctx context.Context, method, path, accept string, payload any) ([]byte, error) {
	var bodyBytes []byte
	if payload != nil {
		var err error
		bodyBytes, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	endpoint := c.baseURL + "/restapi/v2.1/accounts/" + c.accountID + path
	for attempt := range 3 {
		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if bodyBytes != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
			if attempt < 2 {
				wait := time.Duration(1<<attempt) * time.Second
				if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && ra > 0 && ra <= 15 {
					wait = time.Duration(ra) * time.Second
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(wait):
					continue
				}
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(respBody)))
		}
		return respBody, nil
	}
	return nil, fmt.Errorf("%s %s: exhausted retries", method, path)
}

func (c *docuSignClient) createDraftEnvelope(t *testing.T, payload map[string]any) string {
	t.Helper()
	raw, err := c.do(t.Context(), http.MethodPost, "/envelopes", "application/json", payload)
	if err != nil {
		t.Fatalf("create draft envelope: %v", err)
	}
	var resp struct {
		EnvelopeID string `json:"envelopeId"`
		Status     string `json:"status"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode envelope response: %v", err)
	}
	if resp.EnvelopeID == "" {
		t.Fatalf("missing envelopeId in response: %s", raw)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := c.do(ctx, http.MethodPut, "/folders/recyclebin", "application/json", map[string]any{
			"envelopeIds": []string{resp.EnvelopeID},
		}); err != nil {
			t.Logf("cleanup draft envelope %s: %v", resp.EnvelopeID, err)
		}
	})
	return resp.EnvelopeID
}

type dsTabs struct {
	SignHereTabs   []dsTab        `json:"signHereTabs"`
	DateSignedTabs []dsTab        `json:"dateSignedTabs"`
	TextTabs       []dsTab        `json:"textTabs"`
	CheckboxTabs   []dsTab        `json:"checkboxTabs"`
	ListTabs       []dsListTab    `json:"listTabs"`
	RadioGroupTabs []dsRadioGroup `json:"radioGroupTabs"`
}

type dsTab struct {
	TabID        string `json:"tabId"`
	TabLabel     string `json:"tabLabel"`
	Value        string `json:"value"`
	PageNumber   string `json:"pageNumber"`
	XPosition    string `json:"xPosition"`
	YPosition    string `json:"yPosition"`
	Width        string `json:"width"`
	Height       string `json:"height"`
	Required     string `json:"required"`
	Locked       string `json:"locked"`
	Selected     string `json:"selected"`
	MaxLength    string `json:"maxLength"`
	AnchorString string `json:"anchorString"`
}

type dsListTab struct {
	TabLabel   string `json:"tabLabel"`
	Value      string `json:"value"`
	PageNumber string `json:"pageNumber"`
	ListItems  []struct {
		Text     string `json:"text"`
		Value    string `json:"value"`
		Selected string `json:"selected"`
	} `json:"listItems"`
}

type dsRadioGroup struct {
	GroupName string `json:"groupName"`
	Radios    []struct {
		Value      string `json:"value"`
		Selected   string `json:"selected"`
		PageNumber string `json:"pageNumber"`
	} `json:"radios"`
}

type dsRecipients struct {
	Signers []struct {
		RecipientID string `json:"recipientId"`
		Tabs        dsTabs `json:"tabs"`
	} `json:"signers"`
}

func (c *docuSignClient) recipientsWithTabs(t *testing.T, envelopeID string) dsRecipients {
	t.Helper()
	raw, err := c.do(t.Context(), http.MethodGet, "/envelopes/"+envelopeID+"/recipients?include_tabs=true", "application/json", nil)
	if err != nil {
		t.Fatalf("get recipients: %v", err)
	}
	var out dsRecipients
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode recipients: %v\nraw: %s", err, raw)
	}
	return out
}

func (c *docuSignClient) recipientTabs(t *testing.T, envelopeID, recipientID string) dsTabs {
	t.Helper()
	path := fmt.Sprintf("/envelopes/%s/recipients/%s/tabs?include_anchor_tab_locations=true", envelopeID, recipientID)
	raw, err := c.do(t.Context(), http.MethodGet, path, "application/json", nil)
	if err != nil {
		t.Fatalf("get recipient tabs: %v", err)
	}
	var out dsTabs
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode recipient tabs: %v\nraw: %s", err, raw)
	}
	return out
}

func orderFormPDF(t *testing.T) []byte {
	t.Helper()
	src, err := os.ReadFile("examples/order-form.html")
	if err != nil {
		t.Fatal(err)
	}
	return convert(t, string(src), os.DirFS("examples"))
}

// TestDocuSignTransformPdfFields checks that DocuSign's PDF form field
// transformation converts penready's signature field and form controls into
// DocuSign tabs with the expected types, pages, values and flags.
func TestDocuSignTransformPdfFields(t *testing.T) {
	ds := newDocuSignClient(t)
	pdfBytes := orderFormPDF(t)

	envelopeID := ds.createDraftEnvelope(t, map[string]any{
		"emailSubject": "penready CI transformPdfFields",
		"status":       "created",
		"documents": []map[string]any{{
			"documentId":              "1",
			"name":                    "order-form.pdf",
			"fileExtension":           "pdf",
			"documentBase64":          base64.StdEncoding.EncodeToString(pdfBytes),
			"transformPdfFields":      "true",
			"assignTabsToRecipientId": "1",
		}},
		"recipients": map[string]any{
			"signers": []map[string]any{{
				"recipientId":  "1",
				"routingOrder": "1",
				"name":         "CI Signer",
				"email":        "ci-signer@example.com",
			}},
		},
	})

	recipients := ds.recipientsWithTabs(t, envelopeID)
	if len(recipients.Signers) == 0 {
		t.Fatal("no signers returned")
	}
	tabs := recipients.Signers[0].Tabs
	t.Logf("transformed tabs: signHere=%d text=%d checkbox=%d radioGroup=%d list=%d",
		len(tabs.SignHereTabs), len(tabs.TextTabs), len(tabs.CheckboxTabs), len(tabs.RadioGroupTabs), len(tabs.ListTabs))

	// Signature field on page 2.
	var foundSig *dsTab
	for i := range tabs.SignHereTabs {
		if tabs.SignHereTabs[i].TabLabel == "customer_signature" {
			foundSig = &tabs.SignHereTabs[i]
			break
		}
	}
	if foundSig == nil {
		t.Errorf("customer_signature was not transformed into a signHereTab; got %+v", tabs.SignHereTabs)
	} else if foundSig.PageNumber != "2" {
		t.Errorf("customer_signature pageNumber = %q, want 2", foundSig.PageNumber)
	}

	// Text fields (including Turkish characters and page 2 fields).
	texts := map[string]dsTab{}
	for _, tab := range tabs.TextTabs {
		texts[tab.TabLabel] = tab
	}
	for name, want := range map[string]struct {
		page     string
		value    string
		required string
	}{
		"company":         {page: "1", value: "Tortoise & Sons", required: "true"},
		"vat_number":      {page: "1"},
		"invoice_contact": {page: "1", value: "Ayşe Yılmaz", required: "true"},
		"invoice_email":   {page: "1", required: "true"},
		"signer_name":     {page: "2", required: "true"},
		"signature_date":  {page: "2"},
	} {
		got, ok := texts[name]
		if !ok {
			t.Errorf("missing transformed text tab %q", name)
			continue
		}
		if got.PageNumber != want.page {
			t.Errorf("text tab %q pageNumber = %q, want %q", name, got.PageNumber, want.page)
		}
		if want.value != "" && got.Value != want.value {
			t.Errorf("text tab %q value = %q, want %q", name, got.Value, want.value)
		}
		if want.required != "" && got.Required != want.required {
			t.Errorf("text tab %q required = %q, want %q", name, got.Required, want.required)
		}
	}
	if addr, ok := texts["billing_address"]; !ok {
		t.Error("missing transformed text tab billing_address")
	} else if !strings.Contains(addr.Value, "12 Shell Street") || !strings.Contains(addr.Value, "İzmir") {
		t.Errorf("billing_address value = %q, want 12 Shell Street and İzmir", addr.Value)
	}

	// Checkboxes.
	checks := map[string]dsTab{}
	for _, tab := range tabs.CheckboxTabs {
		checks[tab.TabLabel] = tab
	}
	for name, wantSelected := range map[string]string{
		"po_required": "false",
		"newsletter":  "true",
	} {
		got, ok := checks[name]
		if !ok {
			t.Errorf("missing transformed checkbox tab %q", name)
			continue
		}
		if got.Selected != wantSelected {
			t.Errorf("checkbox %q selected = %q, want %q", name, got.Selected, wantSelected)
		}
	}

	// Radio group.
	var billing *dsRadioGroup
	for i := range tabs.RadioGroupTabs {
		if tabs.RadioGroupTabs[i].GroupName == "billing" {
			billing = &tabs.RadioGroupTabs[i]
			break
		}
	}
	if billing == nil {
		t.Errorf("missing transformed radio group billing; got %+v", tabs.RadioGroupTabs)
	} else {
		got := map[string]string{}
		for _, r := range billing.Radios {
			got[r.Value] = r.Selected
		}
		if got["yearly"] != "true" || got["monthly"] != "false" {
			t.Errorf("billing radios = %v, want yearly=true monthly=false", got)
		}
	}

	// Dropdown list.
	var country *dsListTab
	for i := range tabs.ListTabs {
		if tabs.ListTabs[i].TabLabel == "country" {
			country = &tabs.ListTabs[i]
			break
		}
	}
	if country == nil {
		t.Errorf("missing transformed list tab country; got %+v", tabs.ListTabs)
	} else if country.Value != "TR" && country.Value != "Türkiye" {
		t.Errorf("country value = %q, want TR or Türkiye (items: %+v)", country.Value, country.ListItems)
	}
}

// TestDocuSignAnchorText checks that DocuSign locates data-anchor strings in
// penready's PDFs via ToUnicode and places tabs at the field coordinates.
func TestDocuSignAnchorText(t *testing.T) {
	ds := newDocuSignClient(t)
	pdfBytes := orderFormPDF(t)
	doc := open(t, pdfBytes)
	fields := formFields(t, doc)
	mediaBox, err := doc.numbers(doc.pages[1]["MediaBox"])
	if err != nil {
		t.Fatal(err)
	}
	pageH := mediaBox[3] - mediaBox[1]

	envelopeID := ds.createDraftEnvelope(t, map[string]any{
		"emailSubject": "penready CI anchor text",
		"status":       "created",
		"documents": []map[string]any{{
			"documentId":         "1",
			"name":               "order-form.pdf",
			"fileExtension":      "pdf",
			"documentBase64":     base64.StdEncoding.EncodeToString(pdfBytes),
			"transformPdfFields": "false",
		}},
		"recipients": map[string]any{
			"signers": []map[string]any{{
				"recipientId":  "1",
				"routingOrder": "1",
				"name":         "CI Signer",
				"email":        "ci-signer@example.com",
				"tabs": map[string]any{
					"signHereTabs": []map[string]any{{
						"anchorString":             "/sign-customer/",
						"anchorUnits":              "pts",
						"anchorIgnoreIfNotPresent": "false",
					}},
					"dateSignedTabs": []map[string]any{{
						"anchorString":             "/date-customer/",
						"anchorUnits":              "pts",
						"anchorIgnoreIfNotPresent": "false",
					}},
				},
			}},
		},
	})

	tabs := ds.recipientTabs(t, envelopeID, "1")
	checkAnchor := func(kind string, got []dsTab, fieldName string) {
		t.Helper()
		if len(got) != 1 {
			t.Fatalf("%s: got %d tabs, want 1 (%+v)", kind, len(got), got)
		}
		tab := got[0]
		if tab.PageNumber != "2" {
			t.Errorf("%s pageNumber = %q, want 2", kind, tab.PageNumber)
		}
		x, err := strconv.ParseFloat(tab.XPosition, 64)
		if err != nil {
			t.Fatalf("%s invalid xPosition %q: %v", kind, tab.XPosition, err)
		}
		y, err := strconv.ParseFloat(tab.YPosition, 64)
		if err != nil {
			t.Fatalf("%s invalid yPosition %q: %v", kind, tab.YPosition, err)
		}
		rect, err := doc.numbers(fields[fieldName]["Rect"])
		if err != nil {
			t.Fatal(err)
		}
		// data-anchor is placed at the lower-left corner of the field.
		// DocuSign positions tabs relative to the anchor baseline in top-down points.
		wantX := rect[0]
		wantY := pageH - rect[1]
		t.Logf("%s resolved at (%.1f, %.1f), PDF field lower-left is (%.1f, %.1f)", kind, x, y, wantX, wantY)
		if math.Abs(x-wantX) > 25 {
			t.Errorf("%s xPosition = %.1f, want near %.1f", kind, x, wantX)
		}
		if math.Abs(y-wantY) > 45 {
			t.Errorf("%s yPosition = %.1f, want near %.1f", kind, y, wantY)
		}
	}
	checkAnchor("signHere", tabs.SignHereTabs, "customer_signature")
	checkAnchor("dateSigned", tabs.DateSignedTabs, "signature_date")
}

// TestDocuSignMultiSignerAndRender checks anchor placement across multiple
// pages and signers, and verifies DocuSign renders penready's PDF pages.
func TestDocuSignMultiSignerAndRender(t *testing.T) {
	ds := newDocuSignClient(t)
	src := `<!DOCTYPE html>
<html>
<head><style>@page { size: A4; margin: 40pt }</style></head>
<body>
  <h1>Mutual Agreement — İstanbul &amp; Łódź</h1>
  <p>Party A: <input type="text" name="party_a" value="İzmir, Łódź" style="width:160pt"></p>
  <div data-signature="signer_a" data-anchor="/sign-party-a/" style="width:180pt;height:40pt"></div>
  <div style="break-before:page">
    <h2>Page 2 — Party B</h2>
    <div data-signature="signer_b" data-anchor="/sign-party-b/" style="width:180pt;height:40pt"></div>
  </div>
</body>
</html>`
	pdfBytes := convert(t, src, nil)

	envelopeID := ds.createDraftEnvelope(t, map[string]any{
		"emailSubject": "penready CI multi-signer",
		"status":       "created",
		"documents": []map[string]any{{
			"documentId":         "1",
			"name":               "agreement.pdf",
			"fileExtension":      "pdf",
			"documentBase64":     base64.StdEncoding.EncodeToString(pdfBytes),
			"transformPdfFields": "false",
		}},
		"recipients": map[string]any{
			"signers": []map[string]any{
				{
					"recipientId":  "1",
					"routingOrder": "1",
					"name":         "Party A",
					"email":        "party-a@example.com",
					"tabs": map[string]any{
						"signHereTabs": []map[string]any{{
							"anchorString":             "/sign-party-a/",
							"anchorUnits":              "pts",
							"anchorIgnoreIfNotPresent": "false",
						}},
					},
				},
				{
					"recipientId":  "2",
					"routingOrder": "2",
					"name":         "Party B",
					"email":        "party-b@example.com",
					"tabs": map[string]any{
						"signHereTabs": []map[string]any{{
							"anchorString":             "/sign-party-b/",
							"anchorUnits":              "pts",
							"anchorIgnoreIfNotPresent": "false",
						}},
					},
				},
			},
		},
	})

	for recipientID, wantPage := range map[string]string{"1": "1", "2": "2"} {
		tabs := ds.recipientTabs(t, envelopeID, recipientID)
		if len(tabs.SignHereTabs) != 1 {
			t.Errorf("recipient %s: got %d signHereTabs, want 1", recipientID, len(tabs.SignHereTabs))
			continue
		}
		if got := tabs.SignHereTabs[0].PageNumber; got != wantPage {
			t.Errorf("recipient %s signHere pageNumber = %q, want %q", recipientID, got, wantPage)
		}
	}

	// Verify DocuSign can render page 1 cleanly as an image.
	imgBytes, err := ds.do(t.Context(), http.MethodGet, "/envelopes/"+envelopeID+"/documents/1/pages/1/page_image", "image/png", nil)
	if err != nil {
		t.Fatalf("get page image: %v", err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(imgBytes))
	if err != nil {
		t.Fatalf("decode DocuSign page image: %v", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Height <= cfg.Width {
		t.Errorf("unexpected A4 portrait page image: %dx%d (%s)", cfg.Width, cfg.Height, format)
	}
	t.Logf("DocuSign rendered page 1 as %s %dx%d", format, cfg.Width, cfg.Height)
}
