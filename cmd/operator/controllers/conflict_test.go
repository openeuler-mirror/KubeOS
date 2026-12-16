/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2026. All rights reserved.
 * KubeOS is licensed under the Mulan PSL v2.
 * You can use this software according to the terms and conditions of the Mulan PSL v2.
 * You may obtain a copy of Mulan PSL v2 at:
 *     http://license.coscl.org.cn/MulanPSL2
 * THIS SOFTWARE IS PROVIDED ON AN "AS IS" BASIS, WITHOUT WARRANTIES OF ANY KIND, EITHER EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO NON-INFRINGEMENT, MERCHANTABILITY OR FIT FOR A PARTICULAR
 * PURPOSE.
 * See the Mulan PSL v2 for more details.
 */

// Package controllers contains the Reconcile of operator
package controllers

import (
	"context"
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientcorev1 "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"

	upgradev1 "openeuler.org/KubeOS/api/v1alpha1"
	"openeuler.org/KubeOS/pkg/common"
	"openeuler.org/KubeOS/pkg/values"
)

func newNodeWithLabels(name string, labels map[string]string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: labels,
		},
	}
}
func newOSInstanceWithStatus(name string, nodeStatus string, specVer string, statusVer string) *upgradev1.OSInstance {
	return &upgradev1.OSInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: values.OsiNamespace,
		},
		Spec: upgradev1.OSInstanceSpec{
			NodeStatus: nodeStatus,
			SysConfigs: upgradev1.SysConfigs{Version: specVer},
		},
		Status: upgradev1.OSInstanceStatus{
			SysConfigs: upgradev1.SysConfigs{Version: statusVer},
		},
	}
}

func conflictError() error {
	return apierrors.NewConflict(schema.GroupResource{Group: "upgrade.openeuler.org", Resource: "osinstances"}, "node1", errors.New("the object has been modified"))
}

// mockClient is minimal in-memory implementation of common.ReadStatusWriter
type mockClient struct {
	scheme   *runtime.Scheme
	objects  map[string]client.Object
	updateFn func(obj client.Object) error
	gets     int
	updates  int
}

func newMockClient(objects ...client.Object) *mockClient {
	c := &mockClient{
		scheme:  runtime.NewScheme(),
		objects: make(map[string]client.Object),
	}
	_ = clientcorev1.AddToScheme(c.scheme)
	_ = upgradev1.AddToScheme(c.scheme)
	for _, obj := range objects {
		c.objects[obj.GetName()] = obj.DeepCopyObject().(client.Object)
	}
	return c
}

func (c *mockClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object) error {
	c.gets++
	stored, ok := c.objects[key.Name]
	if !ok {
		return apierrors.NewNotFound(schema.GroupResource{}, key.Name)
	}
	reflect.ValueOf(obj).Elem().Set(reflect.ValueOf(stored.DeepCopyObject().(client.Object)).Elem())
	return nil
}

func (c *mockClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return nil
}

func (c *mockClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	c.updates++
	if c.updateFn != nil {
		if err := c.updateFn(obj); err != nil {
			return err
		}
	}
	c.objects[obj.GetName()] = obj.DeepCopyObject().(client.Object)
	return nil
}

func (c *mockClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	c.objects[obj.GetName()] = obj.DeepCopyObject().(client.Object)
	return nil
}

func (c *mockClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	delete(c.objects, obj.GetName())
	return nil
}

func (c *mockClient) DeleteAllOf(ctx context.Context, obj client.Object, opts ...client.DeleteAllOfOption) error {
	return nil
}

func (c *mockClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	c.objects[obj.GetName()] = obj.DeepCopyObject().(client.Object)
	return nil
}

func (c *mockClient) Status() client.StatusWriter {
	return c
}

var _ common.ReadStatusWriter = &mockClient{}

// updateNodeLabelWithRetry must retry the node update when it conflicts with
// a concurrent kubelet node-status update.
func Test_updateNodeLabelWithRetry_conflict(t *testing.T) {
	node := newNodeWithLabels("node1", map[string]string{"a": "b"})
	c := newMockClient(node)

	failures := 2
	c.updateFn = func(obj client.Object) error {
		if failures > 0 {
			failures--
			return conflictError()
		}
		return nil
	}

	if err := updateNodeLabelWithRetry(context.Background(), c, node, values.LabelUpgrading); err != nil {
		t.Fatalf("updateNodeLabelWithRetry failed: %v", err)
	}
	if _, ok := node.Labels[values.LabelUpgrading]; !ok {
		t.Fatalf("label %s missing after retry: %v", values.LabelUpgrading, node.Labels)
	}
	if node.Labels["a"] != "b" {
		t.Fatalf("existing label lost, labels: %v", node.Labels)
	}
	if c.updates != 3 {
		t.Fatalf("expected 3 updates attempt (2 conflicts + 1 success) , got %d", c.updates)
	}
}

// updateNodeLabeWithRetry must not add the label twice and must keep other labels.
func Test_updateNodeLabelWithRetry_idemportent(t *testing.T) {
	node := newNodeWithLabels("node1", map[string]string{values.LabelUpgrading: "", "x": "y"})
	c := newMockClient(node)

	if err := updateNodeLabelWithRetry(context.Background(), c, node, values.LabelUpgrading); err != nil {
		t.Fatalf("updateNodeLabelWithRetry failed: %v", err)
	}
	if c.updates != 0 {
		t.Fatalf("no update should happen when label exists, got %d updates", c.updates)
	}
	if node.Labels["x"] != "y" {
		t.Fatalf("other labels lost: %v", node.Labels)
	}
}

// updateNodeLabelWithRetry must return immediately when the update fails with
// a non-conflict error
func Test_updateNodeLabelWithRetry_otherError(t *testing.T) {
	node := newNodeWithLabels("node1", nil)
	c := newMockClient(node)
	c.updateFn = func(obj client.Object) error {
		return errors.New("some api error")
	}

	err := updateNodeLabelWithRetry(context.Background(), c, node, values.LabelUpgrading)
	if err == nil {
		t.Fatalf("updateNodeLabelWithRetry should fail on non-conflict error")
	}
	if c.updates != 1 {
		t.Fatalf("non-conflict error must not be retried, got %d update", c.updates)
	}
}

// updateOSInstanceSpecWithRetry must re-fetch the latest osinstance and apply
// the mutation on top of it when the update conflicts
func Test_updateOSInstanceSpecWithRetry_conflict(t *testing.T) {
	osInstance := newOSInstanceWithStatus("node1", values.NodeStatusIdle.String(), "sys_1", "")
	c := newMockClient(osInstance)

	failures := 1
	c.updateFn = func(obj client.Object) error {
		if failures > 0 {
			failures--
			//simulate a concurrent writer updating the resourceVersion
			stored := c.objects[obj.GetName()].(*upgradev1.OSInstance)
			stored.ResourceVersion = "9999"
			return conflictError()
		}
		return nil
	}

	mutate := func(latest *upgradev1.OSInstance) error {
		latest.Spec.NodeStatus = values.NodeStatusUpgrade.String()
		latest.Spec.SysConfigs.Version = "sys_2"
		return nil
	}
	if err := updateOSInstanceSpecWithRetry(context.Background(), c, osInstance, mutate); err != nil {
		t.Fatalf("updateOSInstanceSpecWithRetry failed: %v", err)
	}
	if osInstance.Spec.NodeStatus != values.NodeStatusUpgrade.String() {
		t.Fatalf("nodestatus not mutated, got: %s", osInstance.Spec.NodeStatus)
	}
	if osInstance.Spec.SysConfigs.Version != "sys_2" {
		t.Fatalf("sysconfig version not mutated, got: %s", osInstance.Spec.SysConfigs.Version)
	}
}

// deleteNodeLabelWithRetry must remove the label even after conflicts
func Test_deleteNodeLabelWithRetry_conflict(t *testing.T) {
	node := newNodeWithLabels("node1", map[string]string{values.LabelSerial: "", "keep": "me"})
	c := newMockClient(node)

	failures := 2
	c.updateFn = func(obj client.Object) error {
		if failures > 0 {
			failures--
			return conflictError()
		}
		return nil
	}

	if err := deleteNodeLabelWithRetry(context.Background(), c, node, values.LabelSerial); err != nil {
		t.Fatalf("deleteNodeLabelWithRetry failed: %v", err)
	}
	if _, ok := node.Labels[values.LabelSerial]; ok {
		t.Fatalf("label %s still present, labels: %v", values.LabelSerial, node.Labels)
	}
	if node.Labels["keep"] != "me" {
		t.Fatalf("other labels lost: %v", node.Labels)
	}
}

func Test_isPendingSysConfig(t *testing.T) {
	tests := []struct {
		name        string
		node        corev1.Node
		osInstance  upgradev1.OSInstance
		wantPending bool
	}{
		{
			name:        "pending config: spec assigned but label missing and status not reported",
			node:        *newNodeWithLabels("node1", nil),
			osInstance:  *newOSInstanceWithStatus("node1", values.NodeStatusConfig.String(), "sys_1", ""),
			wantPending: true,
		},
		{
			name:        "not pending: configuring label present",
			node:        *newNodeWithLabels("node1", map[string]string{values.LabelConfiguring: ""}),
			osInstance:  *newOSInstanceWithStatus("node1", values.NodeStatusConfig.String(), "sys_1", ""),
			wantPending: false,
		},
		{
			name:        "not pending: upgrading label present",
			node:        *newNodeWithLabels("node1", map[string]string{values.LabelUpgrading: ""}),
			osInstance:  *newOSInstanceWithStatus("node1", values.NodeStatusConfig.String(), "sys_1", ""),
			wantPending: false,
		},
		{
			name:        "not pending: nodestatus is idle",
			node:        *newNodeWithLabels("node1", nil),
			osInstance:  *newOSInstanceWithStatus("node1", values.NodeStatusIdle.String(), "sys_1", ""),
			wantPending: false,
		},
		{
			name:        "not pending: status already reported the spec version (config completed)",
			node:        *newNodeWithLabels("node1", nil),
			osInstance:  *newOSInstanceWithStatus("node1", values.NodeStatusConfig.String(), "sys_1", "sys_1"),
			wantPending: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPendingSysConfig(tt.node, tt.osInstance); got != tt.wantPending {
				t.Errorf("isPendingSysconfig() = %v, want %v", got, tt.wantPending)
			}
		})

	}
}
