// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package googleworkspace

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

const (
	testLicenseProduct = "Google-Apps"
	testLicenseSku     = "1010020027"
	testLicenseNewSku  = "1010020028"
	testLicenseUser    = "dwight.schrute@example.com"
)

type fakeResponse struct {
	status int
	body   string
}

type fakeLicensingApi map[string][]fakeResponse

func (api fakeLicensingApi) RoundTrip(req *http.Request) (*http.Response, error) {
	queue := api[req.Method]
	if len(queue) == 0 {
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
	}
	api[req.Method] = queue[1:]

	return &http.Response{
		StatusCode: queue[0].status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(queue[0].body)),
		Request:    req,
	}, nil
}

func licenseFound(skuId string) fakeResponse {
	return fakeResponse{http.StatusOK, fmt.Sprintf(
		`{"productId":%q,"skuId":%q,"userId":%q,"skuName":"Business"}`, testLicenseProduct, skuId, testLicenseUser)}
}

func licenseError(status int, message string) fakeResponse {
	return fakeResponse{status, fmt.Sprintf(`{"error":{"code":%d,"message":%q}}`, status, message)}
}

func TestUserLicenseApply(t *testing.T) {
	notFound := licenseError(http.StatusNotFound, "Not Found")

	cases := map[string]struct {
		currentSku string
		sku        string
		api        fakeLicensingApi
		wantError  string
	}{
		"create waits until the license is readable": {
			sku: testLicenseSku,
			api: fakeLicensingApi{
				http.MethodPost: {licenseFound(testLicenseSku)},
				http.MethodGet:  {notFound, licenseFound(testLicenseSku)},
			},
		},
		"create adopts an existing license": {
			sku: testLicenseSku,
			api: fakeLicensingApi{
				http.MethodPost: {licenseError(http.StatusPreconditionFailed, alreadyLicensedMessage)},
				http.MethodGet:  {licenseFound(testLicenseSku)},
			},
		},
		"create reports other errors": {
			sku:       testLicenseSku,
			api:       fakeLicensingApi{http.MethodPost: {licenseError(http.StatusBadRequest, "Invalid SKU")}},
			wantError: "Invalid SKU",
		},
		"update waits until the new SKU is readable": {
			currentSku: testLicenseSku,
			sku:        testLicenseNewSku,
			api: fakeLicensingApi{
				http.MethodPatch: {licenseFound(testLicenseNewSku)},
				http.MethodGet:   {notFound, licenseFound(testLicenseNewSku)},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			client := &apiClient{client: &http.Client{Transport: NewTransportWithDefaultRetries(tc.api)}}
			license := resourceUserLicense()

			var state *terraform.InstanceState
			if tc.currentSku != "" {
				current := schema.TestResourceDataRaw(t, license.Schema, map[string]interface{}{
					"product_id": testLicenseProduct,
					"sku_id":     tc.currentSku,
					"user_id":    testLicenseUser,
				})
				current.SetId(userLicenseId(testLicenseProduct, tc.currentSku, testLicenseUser))
				state = current.State()
			}

			diff, err := license.Diff(ctx, state, terraform.NewResourceConfigRaw(map[string]interface{}{
				"product_id": testLicenseProduct,
				"sku_id":     tc.sku,
				"user_id":    testLicenseUser,
			}), client)
			if err != nil {
				t.Fatal(err)
			}

			got, diags := license.Apply(ctx, state, diff, client)

			if tc.wantError != "" {
				if !diags.HasError() || !strings.Contains(diags[0].Summary, tc.wantError) {
					t.Fatalf("got diagnostics %v, want error %q", diags, tc.wantError)
				}
				return
			}
			if diags.HasError() {
				t.Fatal(diags)
			}
			if got == nil {
				t.Fatal("the license is not in the state")
			}
			if want := userLicenseId(testLicenseProduct, tc.sku, testLicenseUser); got.ID != want {
				t.Errorf("got ID %q, want %q", got.ID, want)
			}
			if got.Attributes["sku_name"] != "Business" {
				t.Errorf("got sku_name %q, want %q", got.Attributes["sku_name"], "Business")
			}
		})
	}
}
