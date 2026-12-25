package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	errPeerIPBlock  = errors.New("ipBlock is not allowed here, use --game-ingress-from-cidr")
	errPeerSelector = errors.New("namespaceSelector and podSelector are both required and must not be empty")
	errPeerTrailing = errors.New("unexpected data after the JSON object")
)

// peerListFlag implements flag.Value for the repeatable
// --game-ingress-from-selector flag. Each occurrence is one NetworkPolicyPeer
// as JSON.
type peerListFlag []networkingv1.NetworkPolicyPeer

func (f *peerListFlag) String() string {
	if f == nil || len(*f) == 0 {
		return ""
	}
	out, err := json.Marshal(*f)
	if err != nil {
		return ""
	}
	return string(out)
}

// Set rejects anything but two selectors that are not empty. In a
// NetworkPolicy an empty selector matches everything, so a typo would open the
// game ports to a whole namespace or cluster.
func (f *peerListFlag) Set(value string) error {
	decoder := json.NewDecoder(bytes.NewBufferString(value))
	decoder.DisallowUnknownFields()
	var peer networkingv1.NetworkPolicyPeer
	if err := decoder.Decode(&peer); err != nil {
		return fmt.Errorf("decode network policy peer: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errPeerTrailing
	}
	if peer.IPBlock != nil {
		return errPeerIPBlock
	}
	for _, selector := range []*metav1.LabelSelector{peer.NamespaceSelector, peer.PodSelector} {
		if selector == nil || len(selector.MatchLabels)+len(selector.MatchExpressions) == 0 {
			return errPeerSelector
		}
		if _, err := metav1.LabelSelectorAsSelector(selector); err != nil {
			return fmt.Errorf("invalid selector: %w", err)
		}
	}
	*f = append(*f, peer)
	return nil
}
