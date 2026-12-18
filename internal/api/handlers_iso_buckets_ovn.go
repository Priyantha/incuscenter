package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

func (s *Server) getHTTPConnector(w http.ResponseWriter, r *http.Request, hostID string) *incus.HTTPConnector {
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return nil
	}
	hc, ok := conn.(*incus.HTTPConnector)
	if !ok {
		writeError(w, http.StatusBadRequest, "this operation requires a live Incus SSH/mTLS host")
		return nil
	}
	return hc
}

// --- VM02: Upload ISO Volume to Incus Storage Pool ---

func (s *Server) handleUploadISOVolume(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	type isoUploader interface {
		UploadISOVolume(ctx context.Context, pool, name string, r io.Reader, size int64) (*incus.Operation, error)
		WaitOperation(ctx context.Context, id string) (*incus.Operation, error)
	}
	uploader, ok := conn.(isoUploader)
	if !ok {
		writeError(w, http.StatusBadRequest, "connector does not support ISO uploads")
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "expected multipart/form-data with 'file' field: "+err.Error())
		return
	}

	isoName := strings.TrimSpace(r.URL.Query().Get("name"))
	for {
		part, err := mr.NextPart()
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing 'file' form field in upload")
			return
		}
		if part.FormName() == "name" {
			buf := make([]byte, 256)
			n, _ := part.Read(buf)
			if v := strings.TrimSpace(string(buf[:n])); v != "" {
				isoName = v
			}
			_ = part.Close()
			continue
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		if isoName == "" {
			isoName = strings.TrimSuffix(part.FileName(), ".iso")
		}
		isoName = strings.TrimSpace(isoName)
		if isoName == "" {
			isoName = "uploaded-iso"
		}
		task, _ := s.tasks.Create(r.Context(), hostID, actor, "volume.iso.upload", "default", "iso", pool+"/"+isoName)
		op, upErr := uploader.UploadISOVolume(r.Context(), pool, isoName, part, -1)
		_ = part.Close()
		if upErr != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, "", "failed", upErr.Error())
			}
			writeError(w, http.StatusBadGateway, upErr.Error())
			return
		}
		opID := ""
		if op != nil && op.ID != "" {
			opID = op.ID
			if _, wErr := uploader.WaitOperation(r.Context(), op.ID); wErr != nil {
				if task != nil {
					s.tasks.Complete(r.Context(), task.ID, opID, "failed", wErr.Error())
				}
				writeError(w, http.StatusBadGateway, wErr.Error())
				return
			}
		}
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
		}
		s.collector.PollHost(r.Context(), hostID)
		s.authSvc.RecordAudit(r.Context(), actor, "volume.iso.upload", "volume", hostID+"/"+pool+"/"+isoName, "success", nil)
		writeJSON(w, http.StatusCreated, map[string]any{"status": "uploaded", "pool": pool, "name": isoName})
		return
	}
}

// --- ST10: Incus S3 Storage Buckets & Keys ---

func (s *Server) handleListStorageBuckets(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	buckets, err := hc.ListStorageBuckets(r.Context(), pool)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if buckets == nil {
		buckets = []incus.StorageBucket{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"buckets": buckets})
}

func (s *Server) handleCreateStorageBucket(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	var req struct {
		Name        string `json:"name"`
		Size        string `json:"size"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "bucket name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	bucket, err := hc.CreateStorageBucket(r.Context(), pool, req.Name, req.Size, req.Description)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.bucket.create", "bucket", hostID+"/"+pool+"/"+req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"bucket": bucket})
}

func (s *Server) handleDeleteStorageBucket(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	bucket := r.PathValue("bucket")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteStorageBucket(r.Context(), pool, bucket); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.bucket.delete", "bucket", hostID+"/"+pool+"/"+bucket, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListStorageBucketKeys(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	bucket := r.PathValue("bucket")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	keys, err := hc.ListStorageBucketKeys(r.Context(), pool, bucket)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if keys == nil {
		keys = []incus.StorageBucketKey{}
	}
	// Never return S3 secret-key values on list; secrets are only returned once on creation.
	for i := range keys {
		keys[i].SecretKey = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) handleCreateStorageBucketKey(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	bucket := r.PathValue("bucket")
	var req struct {
		Name        string `json:"name"`
		Role        string `json:"role"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "key name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	key, err := hc.CreateStorageBucketKey(r.Context(), pool, bucket, req.Name, req.Role, req.Description)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.bucket.key.create", "bucket_key", hostID+"/"+pool+"/"+bucket+"/"+req.Name, "success", map[string]any{"role": req.Role})
	writeJSON(w, http.StatusCreated, map[string]any{"key": key})
}

func (s *Server) handleDeleteStorageBucketKey(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	bucket := r.PathValue("bucket")
	keyName := r.PathValue("key")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteStorageBucketKey(r.Context(), pool, bucket, keyName); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.bucket.key.delete", "bucket_key", hostID+"/"+pool+"/"+bucket+"/"+keyName, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- SD04 (OVN Network Peers), SD06 (OVN Load Balancers) & SD07 (BGP) ---

func (s *Server) handleListNetworkPeers(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	peers, err := hc.ListNetworkPeers(r.Context(), network)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if peers == nil {
		peers = []incus.NetworkPeer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers})
}

func (s *Server) handleCreateNetworkPeer(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	var peer incus.NetworkPeer
	if err := json.NewDecoder(r.Body).Decode(&peer); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	peer.Name = strings.TrimSpace(peer.Name)
	if peer.Name == "" {
		writeError(w, http.StatusBadRequest, "peer name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.CreateNetworkPeer(r.Context(), network, peer); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.peer.create", "network_peer", hostID+"/"+network+"/"+peer.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteNetworkPeer(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	peerName := r.PathValue("peer")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteNetworkPeer(r.Context(), network, peerName); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.peer.delete", "network_peer", hostID+"/"+network+"/"+peerName, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListNetworkLoadBalancers(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	lbs, err := hc.ListNetworkLoadBalancers(r.Context(), network)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if lbs == nil {
		lbs = []incus.NetworkLoadBalancer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"load_balancers": lbs})
}

func (s *Server) handleCreateNetworkLoadBalancer(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	var lb incus.NetworkLoadBalancer
	if err := json.NewDecoder(r.Body).Decode(&lb); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	lb.ListenAddress = strings.TrimSpace(lb.ListenAddress)
	if lb.ListenAddress == "" {
		writeError(w, http.StatusBadRequest, "listen_address is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.CreateNetworkLoadBalancer(r.Context(), network, lb); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.lb.create", "network_lb", hostID+"/"+network+"/"+lb.ListenAddress, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteNetworkLoadBalancer(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	listen := r.PathValue("listen")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteNetworkLoadBalancer(r.Context(), network, listen); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.lb.delete", "network_lb", hostID+"/"+network+"/"+listen, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handlePatchHostBGP(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		BGPAddress  string `json:"bgp_address"`
		BGPASN      string `json:"bgp_asn"`
		BGPRouterID string `json:"bgp_routerid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	cfg := map[string]string{}
	if req.BGPAddress != "" {
		cfg["core.bgp_address"] = strings.TrimSpace(req.BGPAddress)
	}
	if req.BGPASN != "" {
		cfg["core.bgp_asn"] = strings.TrimSpace(req.BGPASN)
	}
	if req.BGPRouterID != "" {
		cfg["core.bgp_routerid"] = strings.TrimSpace(req.BGPRouterID)
	}
	if len(cfg) == 0 {
		writeError(w, http.StatusBadRequest, "provide at least one BGP field (bgp_address, bgp_asn, bgp_routerid)")
		return
	}
	if err := hc.PatchServerBGP(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "host.bgp.update", "host", hostID, "success", map[string]any{"keys": fmt.Sprintf("%v", cfg)})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handlePatchNetworkBGP(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	network := r.PathValue("name")
	var req struct {
		PeerName    string `json:"peer_name"`
		PeerAddress string `json:"peer_address"`
		PeerASN     string `json:"peer_asn"`
		Remove      bool   `json:"remove"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.PeerName = strings.TrimSpace(req.PeerName)
	if req.PeerName == "" {
		writeError(w, http.StatusBadRequest, "peer_name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	cfg := map[string]string{}
	if req.Remove {
		cfg["bgp.peers."+req.PeerName+".address"] = ""
		cfg["bgp.peers."+req.PeerName+".asn"] = ""
	} else {
		if req.PeerAddress == "" || req.PeerASN == "" {
			writeError(w, http.StatusBadRequest, "peer_address and peer_asn are required")
			return
		}
		cfg["bgp.peers."+req.PeerName+".address"] = strings.TrimSpace(req.PeerAddress)
		cfg["bgp.peers."+req.PeerName+".asn"] = strings.TrimSpace(req.PeerASN)
	}
	if err := hc.PatchNetworkConfig(r.Context(), network, cfg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "network.bgp.update", "network", hostID+"/"+network, "success", map[string]any{"peer": req.PeerName, "remove": req.Remove})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}
