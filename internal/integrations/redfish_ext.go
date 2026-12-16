package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// FirmwareItem describes one entry from DMTF Redfish /redfish/v1/UpdateService/FirmwareInventory.
type FirmwareItem struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	Updateable bool   `json:"updateable"`
	Health     string `json:"health"`
}

// RedfishSetBootOverride sets Boot.BootSourceOverrideTarget and BootSourceOverrideEnabled on the first ComputerSystem (HO09).
func RedfishSetBootOverride(ctx context.Context, cfg ClientConfig, target, enabled string) error {
	validTargets := map[string]bool{
		"None": true, "Pxe": true, "Cd": true, "Usb": true, "Hdd": true, "BiosSetup": true, "UefiTarget": true,
	}
	validEnabled := map[string]bool{
		"Disabled": true, "Once": true, "Continuous": true,
	}
	if !validTargets[target] {
		return fmt.Errorf("invalid boot target %q", target)
	}
	if !validEnabled[enabled] {
		return fmt.Errorf("invalid boot override mode %q", enabled)
	}
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)

	var systems struct {
		Members []struct {
			ODataID string `json:"@odata.id"`
		} `json:"Members"`
	}
	if err := doGetJSON(ctx, client, base+"/redfish/v1/Systems", "", cfg.Username, cfg.Secret, &systems); err != nil {
		return fmt.Errorf("redfish systems lookup: %w", err)
	}
	if len(systems.Members) == 0 {
		return errors.New("no Redfish ComputerSystem members found")
	}
	sysURI := base + systems.Members[0].ODataID
	body, _ := json.Marshal(map[string]any{
		"Boot": map[string]string{
			"BootSourceOverrideTarget":  target,
			"BootSourceOverrideEnabled": enabled,
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, sysURI, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, cfg.Secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("redfish boot override HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// RedfishFirmwareInventory reads /redfish/v1/UpdateService/FirmwareInventory (HO09).
func RedfishFirmwareInventory(ctx context.Context, cfg ClientConfig) ([]FirmwareItem, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)

	var inv struct {
		Members []struct {
			ODataID string `json:"@odata.id"`
		} `json:"Members"`
	}
	if err := doGetJSON(ctx, client, base+"/redfish/v1/UpdateService/FirmwareInventory", "", cfg.Username, cfg.Secret, &inv); err != nil {
		return nil, fmt.Errorf("redfish firmware inventory: %w", err)
	}
	out := make([]FirmwareItem, 0, len(inv.Members))
	for i, m := range inv.Members {
		if i >= 24 {
			break
		}
		var item struct {
			ID         string `json:"Id"`
			Name       string `json:"Name"`
			Version    string `json:"Version"`
			Updateable bool   `json:"Updateable"`
			Status     struct {
				Health string `json:"Health"`
			} `json:"Status"`
		}
		if err := doGetJSON(ctx, client, base+m.ODataID, "", cfg.Username, cfg.Secret, &item); err == nil {
			out = append(out, FirmwareItem{
				ID:         item.ID,
				Name:       item.Name,
				Version:    item.Version,
				Updateable: item.Updateable,
				Health:     item.Status.Health,
			})
		}
	}
	return out, nil
}

// RedfishSimpleUpdate invokes /redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate (HO09).
func RedfishSimpleUpdate(ctx context.Context, cfg ClientConfig, imageURI string) error {
	imageURI = strings.TrimSpace(imageURI)
	if imageURI == "" {
		return errors.New("image_uri is required")
	}
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)

	body, _ := json.Marshal(map[string]any{
		"ImageURI": imageURI,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, cfg.Secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("redfish simple update HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// RedfishSamplePowerWatts reads the current consumed power in Watts from Redfish telemetry (HO10).
func RedfishSamplePowerWatts(ctx context.Context, cfg ClientConfig) (float64, error) {
	tel, err := QueryRedfish(ctx, cfg)
	if err != nil {
		return 0, err
	}
	if tel.PowerConsumedWatts == nil {
		return 0, errors.New("BMC did not report PowerConsumedWatts")
	}
	return *tel.PowerConsumedWatts, nil
}
