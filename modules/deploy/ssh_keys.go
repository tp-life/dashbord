package deploy

import (
	"encoding/json"
	"errors"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net/http"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.ListSSHKeys()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ssh_keys": keys})
}

func (s *Server) handleCreateSSHKey(w http.ResponseWriter, r *http.Request) {
	var in model.SSHKeyInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	key, err := s.Store.CreateSSHKey(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, key)
}

func (s *Server) handleUpdateSSHKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in model.SSHKeyInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	key, err := s.Store.UpdateSSHKey(id, in)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("SSH 密钥不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, key)
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := s.Store.DeleteSSHKey(id); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("SSH 密钥不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSetHostLocalKeyPath(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := s.Store.GetHost(id); err != nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("机器不存在"))
		return
	}
	var in struct {
		LocalKeyPath string `json:"local_key_path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if err := s.Store.SetHostLocalKeyPath(id, in.LocalKeyPath); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	h, err := s.Store.GetHost(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h)
}
