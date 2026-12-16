package federation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
)

func TestEdDSAHandshakeHeartbeatAndSettlement(t *testing.T) {
	ctx := context.Background()
	key := make([]byte, 32)
	vault, _ := crypto.NewVault(key)

	// Setup Hub DB + Engine
	hubDB, err := db.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer hubDB.Close()
	hubEng := NewEngine(hubDB, vault)
	if _, err := hubEng.SaveConfig(ctx, "hub", "EU Central Hub", "https://hub.example.test", "eu-central", "", 3.0); err != nil {
		t.Fatal(err)
	}
	regTok, err := hubEng.RotateRegistrationToken(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Expose Hub registration & heartbeat endpoints via httptest
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/federation/hub/register", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RegistrationToken string           `json:"registration_token"`
			ProviderID        string           `json:"provider_id"`
			Name              string           `json:"name"`
			Region            string           `json:"region"`
			EndpointURL       string           `json:"endpoint_url"`
			PublicKey         string           `json:"public_key"`
			Manifest          ProviderManifest `json:"manifest"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		cfg, err := hubEng.RegisterProvider(r.Context(), req.RegistrationToken, req.ProviderID, req.Name, req.Region, req.EndpointURL, req.PublicKey, req.Manifest)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hub_public_key": cfg.PublicKey})
	})
	mux.HandleFunc("POST /api/v1/federation/hub/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ProviderID string           `json:"provider_id"`
			Manifest   ProviderManifest `json:"manifest"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err := hubEng.ReceiveHeartbeat(r.Context(), req.ProviderID, tok, req.Manifest); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	hubSrv := httptest.NewServer(mux)
	defer hubSrv.Close()

	// Setup Provider DB + Engine
	provDB, err := db.Open(filepath.Join(t.TempDir(), "prov.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer provDB.Close()
	provEng := NewEngine(provDB, vault)
	if _, err := provEng.SaveConfig(ctx, "provider", "AMS Provider 01", "https://ams.example.test", "nl-ams", hubSrv.URL, 3.0); err != nil {
		t.Fatal(err)
	}

	manifest := ProviderManifest{
		Region: "nl-ams", HostCount: 3, TotalVCPU: 128, TotalMemoryGB: 512, InstanceCount: 42, Currency: "EUR",
		ReportedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := provEng.SelfRegisterWithHub(ctx, hubSrv.URL, regTok, manifest); err != nil {
		t.Fatalf("SelfRegisterWithHub failed: %v", err)
	}
	if err := provEng.SendHeartbeatToHub(ctx, manifest); err != nil {
		t.Fatalf("SendHeartbeatToHub failed: %v", err)
	}

	providers, err := hubEng.ListProviders(ctx)
	if err != nil || len(providers) != 1 || providers[0].Status != "online" || providers[0].Manifest.TotalVCPU != 128 {
		t.Fatalf("unexpected hub providers: %+v err=%v", providers, err)
	}

	// Verify settlement math (3% hub fee on €100.00 = €3.00 fee, €97.00 payout).
	s := ComputeSettlement(providers[0].ID, 10000, 3.0)
	if s.HubFeeCents != 300 || s.ProviderPayout != 9700 {
		t.Fatalf("unexpected settlement: %+v", s)
	}
}
