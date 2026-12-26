#!/usr/bin/env ruby

require 'yaml'

excluded_kinds = %w[
  BackupStorageClass
  ConfigMap
  Job
  Namespace
  Plugin
  Secret
  VMNodeScrape
  VMPodScrape
  VMServiceScrape
  ValidatingAdmissionPolicy
  ValidatingAdmissionPolicyBinding
]

documents = YAML.load_stream($stdin.read).compact
documents.reject! do |document|
  rbac_names = %w[
    everest-controller-bootstrap
    everest-controller-bootstrap-role
    everest-controller-builtin-manifests
    everest-controller-builtin-manifests-role
    openeverest-plugin-hub-installer
  ]

  excluded_kinds.include?(document['kind']) ||
    rbac_names.include?(document.dig('metadata', 'name')) ||
    document.dig('metadata', 'name') == 'everest-controller-uninstall-check'
end

puts YAML.dump_stream(*documents)
