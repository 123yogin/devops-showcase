#!/usr/bin/env bash
# One-time bootstrap of the platform on a fresh Ubuntu VM. Idempotent.
# After this, every change goes through Git (Argo CD applies it).
set -euo pipefail
cd "$(dirname "$0")"

# 1. k3s with hard resource limits
sudo install -D -m 600 k3s/config.yaml /etc/rancher/k3s/config.yaml
sudo install -D -m 644 k3s/k3s-limits.conf /etc/systemd/system/k3s.service.d/limits.conf
sudo install -D -m 644 k3s/kubepods-limits.conf /etc/systemd/system/kubepods.slice.d/limits.conf
curl -sfL https://get.k3s.io | sudo INSTALL_K3S_VERSION="v1.37.3+k3s1" sh -
sudo systemctl daemon-reload

# 2. Kubeconfig for the current user, private (0600)
install -d -m 700 ~/.kube
sudo cat /etc/rancher/k3s/k3s.yaml > ~/.kube/config && chmod 600 ~/.kube/config
export KUBECONFIG=~/.kube/config

# 3. Grafana admin secret: random, never in Git
kubectl create namespace monitoring --dry-run=client -o yaml | kubectl apply -f -
if ! kubectl -n monitoring get secret grafana-admin >/dev/null 2>&1; then
  install -d -m 700 ~/.secrets
  PW=$(openssl rand -base64 30 | tr -d '/+=' | cut -c1-32)
  umask 077; printf 'admin\n%s\n' "$PW" > ~/.secrets/showcase-grafana.txt
  kubectl -n monitoring create secret generic grafana-admin \
    --from-literal=admin-user=admin --from-literal=admin-password="$PW"
fi

# 4. Argo CD (core), then hand everything else to GitOps
kubectl apply --server-side -k argocd/
kubectl -n argocd rollout status statefulset/argocd-application-controller --timeout=300s
kubectl apply -f ../argocd/root.yaml
