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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	upgradev1 "openeuler.org/KubeOS/api/v1alpha1"
	"openeuler.org/KubeOS/pkg/common"
)

// updateOSInstanceSpecWithRetry updates the osinstance spec with the mutate
// function. The osinstance may be updated concurrently (e.g. by os-proxy or
// another reconcile), which makes r.Update fail with a conflict error. In that
// cases the latest oninstance is fetched and the mutation is applied on top of
// it, then the update is retried
func updateOSInstanceSpecWithRetry(ctx context.Context, r common.ReadStatusWriter,
	osInstance *upgradev1.OSInstance, mutate func(osInstance *upgradev1.OSInstance) error) error {
	return retryOnConflict(func() error {
		latest := &upgradev1.OSInstance{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: osInstance.Namespace,
			Name: osInstance.Name}, latest); err != nil {
			return err
		}
		if err := mutate(latest); err != nil {
			return err
		}
		log.V(1).Info("Wait to update osinstance name:" + latest.Name)
		if err := r.Update(ctx, latest); err != nil {
			return err
		}
		*osInstance = *latest
		return nil
	})
}

// updateNodeLabelWithRetry adds the label with the given key to the node. The
// node object is updated very frequently by kubelet (node status heartbeats),
// so updating the node from the operator often fails with conflict error.
// Always fetch the latest node, re-apply the label and retry the update
func updateNodeLabelWithRetry(ctx context.Context, r common.ReadStatusWriter,
	node *corev1.Node, labelKey string) error {
	return retryOnConflict(func() error {
		latest := &corev1.Node{}
		if err := r.Get(ctx, types.NamespacedName{Name: node.Name}, latest); err != nil {
			return err
		}
		if _, ok := latest.Labels[labelKey]; ok {
			// the label already exists, nothing to do
			*node = *latest
			return nil
		}
		if latest.Labels == nil {
			latest.Labels = make(map[string]string)
		}
		latest.Labels[labelKey] = ""
		if err := r.Update(ctx, latest); err != nil {
			return err
		}
		*node = *latest
		return nil
	})
}

// deleteNodeLabelWithRetry remove the label with the given key from the node.
// It retries on conflict by re-fetching the latest node object.
func deleteNodeLabelWithRetry(ctx context.Context, r common.ReadStatusWriter,
	node *corev1.Node, labelKey string) error {
	return retryOnConflict(func() error {
		latest := &corev1.Node{}
		if err := r.Get(ctx, types.NamespacedName{Name: node.Name}, latest); err != nil {
			return err
		}
		if _, ok := latest.Labels[labelKey]; !ok {
			// the label already absent, nothing to do
			*node = *latest
			return nil
		}
		delete(latest.Labels, labelKey)
		if err := r.Update(ctx, latest); err != nil {
			return err
		}
		*node = *latest
		return nil
	})
}

// retryOnConflict retries fn while it returns a conflict error, using the
// client-go default backoff. Any other error is returned immediately.
func retryOnConflict(fn func() error) error {
	return retry.RetryOnConflict(retry.DefaultRetry, fn)
}
