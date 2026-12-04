package collector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

type PriceTarget struct {
	Provider     string `json:"provider"`
	Region       string `json:"region"`
	AZ           string `json:"availabilityZone"`
	InstanceType string `json:"instanceType"`
}
type PriceQuote struct {
	Target         PriceTarget
	Spot, OnDemand float64
	ObservedAt     time.Time
	Evidence       map[string]interface{}
}

func (t PriceTarget) validate() error {
	if t.Provider != "AWS" || !regexp.MustCompile(`^[a-z]{2}-[a-z]+-[0-9]+$`).MatchString(t.Region) || !regexp.MustCompile(`^`+regexp.QuoteMeta(t.Region)+`[a-z]$`).MatchString(t.AZ) || !regexp.MustCompile(`^[a-z0-9-]+\.[a-z0-9]+$`).MatchString(t.InstanceType) {
		return invalidInput("AWS region/AZ/instance target")
	}
	return nil
}
func (q PriceQuote) validate(t PriceTarget, now time.Time) error {
	if q.Target != t || !finiteNumber(q.Spot) || !finiteNumber(q.OnDemand) || q.Spot <= 0 || q.OnDemand <= 0 || q.ObservedAt.IsZero() || q.ObservedAt.After(now) || now.Sub(q.ObservedAt) > time.Minute {
		return invalidInput("price quote identity/value/time")
	}
	return nil
}
func (r *Reconciler) fetchAWSPrices(ctx context.Context, t PriceTarget, now time.Time) (PriceQuote, error) {
	q := PriceQuote{Target: t, ObservedAt: now, Evidence: map[string]interface{}{}}
	if err := t.validate(); err != nil {
		return q, err
	}
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(t.Region))
	if err != nil {
		return q, fmt.Errorf("AWS credential configuration unavailable")
	}
	cred, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return q, fmt.Errorf("AWS credentials unavailable")
	}
	query := url.Values{"Action": {"DescribeSpotPriceHistory"}, "Version": {"2016-11-15"}, "AvailabilityZone": {t.AZ}, "InstanceType.1": {t.InstanceType}, "ProductDescription.1": {"Linux/UNIX"}, "StartTime": {now.Format(time.RFC3339)}, "EndTime": {now.Format(time.RFC3339)}}
	// StartTime also returns the last price change before the requested instant.
	body, err := r.awsRequest(ctx, cred, "ec2", t.Region, "https://ec2."+t.Region+".amazonaws.com/", []byte(query.Encode()), "", now)
	if err != nil {
		return q, err
	}
	q.Spot, q.Evidence["spotPriceEffectiveAt"], q.Evidence["spotRequestId"], err = parseSpot(body, t, now)
	if err != nil {
		return q, err
	}
	filters := []map[string]string{}
	for k, v := range map[string]string{"regionCode": t.Region, "instanceType": t.InstanceType, "operatingSystem": "Linux", "tenancy": "Shared", "preInstalledSw": "NA", "capacitystatus": "Used", "operation": "RunInstances"} {
		filters = append(filters, map[string]string{"Type": "TERM_MATCH", "Field": k, "Value": v})
	}
	var products []string
	next := ""
	for page := 0; page < 20; page++ {
		input := map[string]interface{}{"ServiceCode": "AmazonEC2", "Filters": filters, "MaxResults": 100}
		if next != "" {
			input["NextToken"] = next
		}
		b, _ := json.Marshal(input)
		body, err = r.awsRequest(ctx, cred, "pricing", "us-east-1", "https://api.pricing.us-east-1.amazonaws.com/", b, "AWSPriceListService.GetProducts", now)
		if err != nil {
			return q, err
		}
		var data struct {
			PriceList []string
			NextToken string
		}
		if json.Unmarshal(body, &data) != nil {
			return q, invalidInput("AWS price JSON")
		}
		products = append(products, data.PriceList...)
		next = data.NextToken
		if next == "" {
			break
		}
	}
	if next != "" {
		return q, invalidInput("price pagination exceeds limit")
	}
	q.OnDemand, q.Evidence["onDemandSKU"], err = parseOnDemand(products, t, now)
	return q, err
}
func (r *Reconciler) awsRequest(ctx context.Context, cred aws.Credentials, service, region, endpoint string, body []byte, target string, now time.Time) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	if target != "" {
		req.Header.Set("Content-Type", "application/x-amz-json-1.1")
		req.Header.Set("X-Amz-Target", target)
	}
	hash := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(ctx, cred, req, hex.EncodeToString(hash[:]), service, region, now); err != nil {
		return nil, fmt.Errorf("AWS request signing failed")
	}
	resp, err := r.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("AWS %s transport failure", service)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("AWS %s HTTP %d", service, resp.StatusCode)
	}
	return readLimited(resp.Body, 8*1024*1024)
}
func parseSpot(body []byte, t PriceTarget, now time.Time) (float64, string, string, error) {
	var response struct {
		RequestID string `xml:"requestId"`
		NextToken string `xml:"nextToken"`
		Items     []struct {
			AZ        string `xml:"availabilityZone"`
			Type      string `xml:"instanceType"`
			Product   string `xml:"productDescription"`
			Price     string `xml:"spotPrice"`
			Timestamp string `xml:"timestamp"`
		} `xml:"spotPriceHistorySet>item"`
	}
	if xml.Unmarshal(body, &response) != nil || response.NextToken != "" {
		return 0, "", "", invalidInput("incomplete Spot response")
	}
	var latest time.Time
	var price float64
	for _, item := range response.Items {
		at, e := time.Parse(time.RFC3339, item.Timestamp)
		p, f := strconv.ParseFloat(item.Price, 64)
		if e != nil || f != nil || at.After(now) || item.AZ != t.AZ || item.Type != t.InstanceType || item.Product != "Linux/UNIX" || p <= 0 || !finiteNumber(p) {
			return 0, "", "", invalidInput("Spot product/price mismatch")
		}
		if at.After(latest) {
			latest = at
			price = p
		}
	}
	if latest.IsZero() {
		return 0, "", "", invalidInput("Spot price missing")
	}
	return price, latest.Format(time.RFC3339), response.RequestID, nil
}
func parseOnDemand(products []string, t PriceTarget, now time.Time) (float64, string, error) {
	values := map[string]float64{}
	for _, raw := range products {
		var p struct {
			Product struct {
				SKU        string
				Attributes map[string]string
			}
			Terms struct {
				OnDemand map[string]struct {
					EffectiveDate   string
					PriceDimensions map[string]struct {
						Unit, BeginRange, EndRange string
						PricePerUnit               map[string]string
					}
				}
			}
		}
		if json.Unmarshal([]byte(raw), &p) != nil {
			return 0, "", invalidInput("OD product JSON")
		}
		for k, v := range map[string]string{"regionCode": t.Region, "instanceType": t.InstanceType, "operatingSystem": "Linux", "tenancy": "Shared", "preInstalledSw": "NA", "capacitystatus": "Used", "operation": "RunInstances"} {
			if p.Product.Attributes[k] != v {
				return 0, "", invalidInput("OD product mismatch")
			}
		}
		for _, term := range p.Terms.OnDemand {
			at, e := time.Parse(time.RFC3339, term.EffectiveDate)
			if e != nil || at.After(now) {
				continue
			}
			for _, d := range term.PriceDimensions {
				if d.Unit != "Hrs" || d.BeginRange != "0" || d.EndRange != "Inf" {
					continue
				}
				v, e := strconv.ParseFloat(d.PricePerUnit["USD"], 64)
				if e != nil || v <= 0 || !finiteNumber(v) {
					return 0, "", invalidInput("OD price")
				}
				if old, ok := values[p.Product.SKU]; ok && old != v {
					return 0, "", invalidInput("ambiguous OD terms")
				}
				values[p.Product.SKU] = v
			}
		}
	}
	if len(values) != 1 {
		return 0, "", invalidInput("expected exactly one OD SKU")
	}
	for sku, v := range values {
		return v, sku, nil
	}
	panic("unreachable")
}
