package domain

import (
	"errors"
	"testing"
	"time"
)

func TestDeviceIdentityDeterministicID(t *testing.T) {
	a := DeviceIdentity{
		ControlURL:   "HTTPS://ControlPlane.Tailscale.com/",
		NetworkID:    "Tailnet-1",
		AccountScope: "Alice@Example.com",
		TargetKind:   TargetKindNode,
		TargetKey:    "node-abc",
	}
	b := DeviceIdentity{
		ControlURL:   "https://controlplane.tailscale.com",
		NetworkID:    "tailnet-1",
		AccountScope: "alice@example.com",
		TargetKind:   TargetKindNode,
		TargetKey:    "node-abc",
	}
	if a.SyncEntityID() != b.SyncEntityID() {
		t.Fatalf("expected deterministic sync ID match: %s vs %s", a.SyncEntityID(), b.SyncEntityID())
	}
	c := b
	c.AccountScope = "bob@example.com"
	if a.SyncEntityID() == c.SyncEntityID() {
		t.Fatal("different account scope must produce distinct device sync ID")
	}
}

func TestEvaluateAccessPolicyAndRoutes(t *testing.T) {
	pol := DefaultAccessPolicy()
	if pol.RelayEnabled || pol.AllowSaveCredentials || pol.AllowAutoClipboard || pol.AllowMicrophone {
		t.Fatal("default access policy must deny relay, save credentials, auto clipboard, and microphone")
	}
	if !pol.AllowFileTransfer || !pol.AllowAudioOutput {
		t.Fatal("default access policy must allow file transfer and audio output")
	}

	// Relay disabled -> denied.
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindNode, TargetKey: "n1", Protocol: ProtocolSSH, Purpose: PurposeTerminal, ViaServerRelay: true,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when relay disabled, got %v", err)
	}

	// Relay enabled without explicit grant -> denied.
	pol.RelayEnabled = true
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindNode, TargetKey: "n1", Protocol: ProtocolSSH, Purpose: PurposeTerminal, ViaServerRelay: true,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for ungranted target, got %v", err)
	}

	// Relay granted for ssh only -> ssh allowed, rdp denied.
	pol.RelayGrants = []RelayGrant{{TargetKey: "n1", Protocols: []string{ProtocolSSH}}}
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindNode, TargetKey: "n1", Protocol: ProtocolSSH, Purpose: PurposeTerminal, ViaServerRelay: true,
	}); err != nil {
		t.Fatalf("expected granted ssh relay to succeed, got %v", err)
	}
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindNode, TargetKey: "n1", Protocol: ProtocolRDP, Purpose: PurposeDesktop, ViaServerRelay: true,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ungranted rdp relay to be denied, got %v", err)
	}

	// Subnet target must fall within authorized routes.
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindSubnet, TargetKey: "192.168.10.5", TargetIP: "192.168.10.5",
		Protocol: ProtocolSSH, Purpose: PurposeTerminal, AuthorizedRoutes: []string{"10.0.0.0/24"},
	}); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("expected ErrNoRoute for out-of-range subnet target, got %v", err)
	}
	if err := EvaluateAccess(pol, AccessRequest{
		TargetKind: TargetKindSubnet, TargetKey: "10.0.0.25", TargetIP: "10.0.0.25",
		Protocol: ProtocolSSH, Purpose: PurposeTerminal, AuthorizedRoutes: []string{"10.0.0.0/24"},
	}); err != nil {
		t.Fatalf("expected authorized subnet target to pass, got %v", err)
	}
}

func TestValidateCredentialUseAndResume(t *testing.T) {
	prof := &ConnectionProfile{ID: "p1", DeviceID: "d1", Purpose: PurposeTerminal, Protocol: ProtocolSSH, AuthType: AuthPassword}
	trust := &TrustRecord{Fingerprint: "SHA256:aaa"}
	if err := ValidateCredentialUse(CredentialCheckInput{
		Profile: prof, Trust: trust, ObservedHostKeyFP: "SHA256:bbb",
	}); !errors.Is(err, ErrIdentityChanged) {
		t.Fatalf("expected ErrIdentityChanged, got %v", err)
	}
	if err := ValidateCredentialUse(CredentialCheckInput{
		Profile: prof, ScopeChanged: true,
	}); !errors.Is(err, ErrCredentialSealed) {
		t.Fatalf("expected ErrCredentialSealed on scope change, got %v", err)
	}

	now := time.Now().UTC()
	dl := now.Add(10 * time.Minute)
	sess := &RemoteSession{
		ID: "s1", DeviceID: "d1", Purpose: PurposeTerminal, Protocol: ProtocolSSH,
		State: SessionResumable, ClientDigest: "digest-a", AuthGeneration: "gen-1",
		ScopeKey: "scope-1", ResumeDeadline: &dl,
	}
	if err := CanResumeSession(ResumeCheckInput{
		Session: sess, ClientDigest: "digest-other", CurrentAuthGen: "gen-1", CurrentScopeKey: "scope-1",
		Policy: DefaultAccessPolicy(), Now: now,
	}); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired for wrong client digest, got %v", err)
	}
	if err := CanResumeSession(ResumeCheckInput{
		Session: sess, ClientDigest: "digest-a", CurrentAuthGen: "gen-1", CurrentScopeKey: "scope-2",
		Policy: DefaultAccessPolicy(), Now: now,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on network scope change, got %v", err)
	}
	if err := CanResumeSession(ResumeCheckInput{
		Session: sess, ClientDigest: "digest-a", CurrentAuthGen: "gen-1", CurrentScopeKey: "scope-1",
		Policy: DefaultAccessPolicy(), Now: now.Add(20 * time.Minute),
	}); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("expected ErrSessionExpired past deadline, got %v", err)
	}
}
