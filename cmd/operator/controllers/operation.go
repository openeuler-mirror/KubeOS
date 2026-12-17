/*
 * Copyright (c) Huawei Technologies Co., Ltd. 2023. All rights reserved.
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
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	upgradev1 "openeuler.org/KubeOS/api/v1alpha1"
	"openeuler.org/KubeOS/pkg/common"
	"openeuler.org/KubeOS/pkg/values"
)

type operation interface {
	updateNodes(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
		nodes []corev1.Node, limit int) (int, []error)
	updateNodeAndOSins(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
		node *corev1.Node, osInstance *upgradev1.OSInstance) error
	getOpsLabel() opsLabel
}

type upgradeOps struct {
	label opsLabel
}

func (u upgradeOps) getOpsLabel() opsLabel {
	return u.label
}

func (u upgradeOps) updateNodes(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	nodes []corev1.Node, limit int) (int, []error) {
	var count = 0
	var errList []error
	for _, node := range nodes {
		if count >= limit {
			break
		}
		osVersionNode := node.Status.NodeInfo.OSImage
		if os.Spec.OSVersion != osVersionNode {
			log.Info("Upgrading node " + node.Name)
			var osInstance upgradev1.OSInstance
			if err := r.Get(ctx, types.NamespacedName{Namespace: values.OsiNamespace, Name: node.Name}, &osInstance); err != nil {
				if err = client.IgnoreNotFound(err); err != nil {
					log.Error(err, "osInstance not found "+node.Name, ", maybe the os-proxy initialization is not complete. "+
						"Restart the reconcile and wait until it is complete.")
					return count, []error{err}
				}
				log.Error(err, "failed to get osInstance "+node.Name+"skip this node")
				errList = append(errList, err)
				continue
			}
			if err := u.updateNodeAndOSins(ctx, r, os, &node, &osInstance); err != nil {
				log.Error(err, "failed to update node and osinstance ,skip this node ")
				errList = append(errList, err)
				continue
			}
			count++
		}
	}
	if count == 0 && os.Spec.ExecutionMode == ExecutionModeSerial {
		if errList = deleteSerialLabel(ctx, r, nodes); len(errList) != 0 {
			log.Error(nil, "failed to delete nodes serial label")
		}
	}
	if len(errList) > 0 {
		return count, errList
	}
	return count, nil

}

func deleteSerialLabel(ctx context.Context, r common.ReadStatusWriter, nodes []corev1.Node) []error {
	var errList []error
	for _, node := range nodes {
		if _, ok := node.Labels[values.LabelSerial]; ok {
			if err := deleteNodeLabelWithRetry(ctx, r, &node, values.LabelSerial); err != nil {
				log.Error(err, "unable to delete serial label ", "node", node.Name+", skip this node")
				errList = append(errList, err)
				continue
			}
			log.Info("delete node " + node.Name + " serial label " + values.LabelSerial + " successfully")
		}
	}
	if len(errList) > 0 {
		return errList
	}
	return nil
}

func (u upgradeOps) updateNodeAndOSins(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	node *corev1.Node, osInstance *upgradev1.OSInstance) error {
	mutate := func(latest *upgradev1.OSInstance) error {
		if latest.Spec.UpgradeConfigs.Version != os.Spec.UpgradeConfigs.Version {
			if err := deepCopySpecConfigs(os, latest, values.UpgradeConfigName); err != nil {
				return err
			}
		}
		if latest.Spec.SysConfigs.Version != os.Spec.SysConfigs.Version {
			if err := deepCopySpecConfigs(os, latest, values.SysConfigName); err != nil {
				return err
			}
			// exchange "grub.cmdline.current" and "grub.cmdline.next"
			for i, config := range latest.Spec.SysConfigs.Configs {
				if config.Model == "grub.cmdline.current" {
					latest.Spec.SysConfigs.Configs[i].Model = "grub.cmdline.next"
				}
				if config.Model == "grub.cmdline.next" {
					latest.Spec.SysConfigs.Configs[i].Model = "grub.cmdline.current"
				}
			}
		}
		latest.Spec.NodeStatus = values.NodeStatusUpgrade.String()
		latest.Spec.NamespacedName = upgradev1.NamespacedName{Name: os.Name, Namespace: os.Namespace}
		return nil
	}
	log.V(1).Info("Wait to update osinstance name:" + osInstance.Name + " node name is " + node.Name)
	if err := updateOSInstanceSpecWithRetry(ctx, r, osInstance, mutate); err != nil {
		log.Error(err, "unable to update", "osInstance", osInstance.Name)
		return err
	}
	log.Info("Update osinstance spec successfully")
	// add node upgrading label
	if err := updateNodeLabelWithRetry(ctx, r, node, values.LabelUpgrading); err != nil {
		log.Error(err, "unable to label", "node", node.Name)
		return err
	}
	log.Info("Add node upgrading label " + values.LabelUpgrading + " successfully")
	return nil
}

type configOps struct {
	label opsLabel
}

func (c configOps) getOpsLabel() opsLabel {
	return c.label
}

func (c configOps) updateNodes(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	nodes []corev1.Node, limit int) (int, []error) {
	var count = 0
	var errList []error
	for _, node := range nodes {
		if count >= limit {
			break
		}
		var osInstance upgradev1.OSInstance
		if err := r.Get(ctx, types.NamespacedName{Namespace: os.GetObjectMeta().GetNamespace(), Name: node.Name}, &osInstance); err != nil {
			if err = client.IgnoreNotFound(err); err != nil {
				log.Error(err, "osInstance not found "+node.Name, ", maybe the os-proxy initialization is not complete. "+
					"Restart the reconcile and wait until it is complete.")
				return count, []error{err}
			}
			log.Error(err, "failed to get osInstance "+node.Name+", skip this node")
			errList = append(errList, err)
			continue
		}
		if os.Spec.SysConfigs.Version != osInstance.Spec.SysConfigs.Version {
			log.Info("Configuring node " + node.Name)
			if err := c.updateNodeAndOSins(ctx, r, os, &node, &osInstance); err != nil {
				log.Error(err, "failed to update node and osinstance ,skip this node ")
				errList = append(errList, err)
				continue
			}
			count++
		} else if isPendingSysConfig(node, osInstance) {
			// The sysconfig spec was already assigned in a former reconcile, but
			// the configuring label is missing on the node (e.g. the label update
			// conflicted with a concurrent kubele node-status update and was
			// skipped, while the osinstance spec update had already succeeded).
			// The version check above would skip such a node forever, leaving the
			// config unexecuted, so re-add to execute the pending config.
			log.Info("Node " + node.Name + " has pending sysconfig " + osInstance.Spec.SysConfigs.Version +
				" without configuring label, re-add the label to recover it")
			if err := updateNodeLabelWithRetry(ctx, r, &node, values.LabelConfiguring); err != nil {
				log.Error(err, "failed to recover pending config, skip this node ")
				errList = append(errList, err)
				continue
			}
			count++
		}
	}
	if count == 0 && os.Spec.ExecutionMode == ExecutionModeSerial {
		if errList = deleteSerialLabel(ctx, r, nodes); len(errList) != 0 {
			log.Error(nil, "failed to delete nodes serial label")
		}
	}
	if len(errList) > 0 {
		return count, errList
	}
	return count, errList

}

// isPendingSysConfig reports whether the node has a sysconfig assignment which
// was already written to the osinstance spec (nodestatus is "config") but was
// never executed: the node carries neither the configuring label nor the upgrading
// label and the osinstance status has not reported the spec version yet. The
// osinstance status check also excludes the transient status in which os-proxy
// remove the label after successful config bur has not reset nodestatus
// back to "idle" yet, so a completed config is never re-triggered.
func isPendingSysConfig(node corev1.Node, osInstance upgradev1.OSInstance) bool {
	if _, ok := node.Labels[values.LabelConfiguring]; ok {
		return false
	}
	if _, ok := node.Labels[values.LabelUpgrading]; ok {
		return false
	}
	if osInstance.Spec.NodeStatus != values.NodeStatusConfig.String() {
		return false
	}
	return osInstance.Status.SysConfigs.Version != osInstance.Spec.SysConfigs.Version
}

func (c configOps) updateNodeAndOSins(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	node *corev1.Node, osInstance *upgradev1.OSInstance) error {
	mutate := func(latest *upgradev1.OSInstance) error {
		if err := deepCopySpecConfigs(os, latest, values.SysConfigName); err != nil {
			return err
		}
		latest.Spec.NodeStatus = values.NodeStatusConfig.String()
		latest.Spec.NamespacedName = upgradev1.NamespacedName{Name: os.Name, Namespace: os.Namespace}
		return nil
	}
	log.V(1).Info("Wait to update osinstance name:" + osInstance.Name + " node name is " + node.Name)
	if err := updateOSInstanceSpecWithRetry(ctx, r, osInstance, mutate); err != nil {
		log.Error(err, "unable to update", "osInstance", osInstance.Name)
		return err
	}
	log.Info("Update osinstance spec successfully")

	if err := updateNodeLabelWithRetry(ctx, r, node, values.LabelConfiguring); err != nil {
		log.Error(err, "unable to label", "node", node.Name)
		return err
	}
	log.Info("Add node configuring label " + values.LabelConfiguring + " successfully")
	return nil
}

type serialOps struct {
	label opsLabel
}

func (s serialOps) getOpsLabel() opsLabel {
	return s.label
}

func (s serialOps) updateNodes(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	nodes []corev1.Node, limit int) (int, []error) {
	var count int
	var errList []error
	for _, node := range nodes {
		if count >= limit {
			break
		}
		var osInstance upgradev1.OSInstance
		if err := r.Get(ctx, types.NamespacedName{Namespace: os.GetObjectMeta().GetNamespace(), Name: node.Name}, &osInstance); err != nil {
			if err = client.IgnoreNotFound(err); err != nil {
				log.Error(err, "osInstance not found "+node.Name, ", maybe the os-proxy initialization is not complete. "+
					"Restart the reconcile and wait until it is complete.")
				return count, []error{err}
			}
			log.Error(err, "failed to get osInstance "+node.Name+", skip this node")
			errList = append(errList, err)
			continue
		}
		switch s.getOpsLabel().label {
		case values.LabelUpgrading:
			if os.Spec.OSVersion != node.Status.NodeInfo.OSImage {
				log.Info("Add Serial Label to node " + node.Name)
				if err := s.updateNodeAndOSins(ctx, r, os, &node, &osInstance); err != nil {
					log.Error(err, "failed to update node and osinstance ,skip this node ")
					errList = append(errList, err)
					continue
				}
				count++
			}
		case values.LabelConfiguring:
			if os.Spec.SysConfigs.Version != osInstance.Spec.SysConfigs.Version {
				log.Info("Add Serial Label to node " + node.Name)
				if err := s.updateNodeAndOSins(ctx, r, os, &node, &osInstance); err != nil {
					log.Error(err, "failed to update node and osinstance ,skip this node ")
					errList = append(errList, err)
					continue
				}
				count++
			}
		default:
			log.Error(nil, "ops "+s.getOpsLabel().label+" cannot be recognized")
			return count, []error{fmt.Errorf("%s", "ops "+s.getOpsLabel().label+" cannot be recognized")}
		}
	}
	if len(errList) == 0 {
		return count, nil
	}
	return count, errList
}
func (s serialOps) updateNodeAndOSins(ctx context.Context, r common.ReadStatusWriter, os *upgradev1.OS,
	node *corev1.Node, osInstance *upgradev1.OSInstance) error {
	if err := updateNodeLabelWithRetry(ctx, r, node, values.LabelSerial); err != nil {
		log.Error(err, "unable to label", "node", node.Name)
		return err
	}
	log.Info("Add node serial label " + values.LabelSerial + " successfully")
	return nil
}
