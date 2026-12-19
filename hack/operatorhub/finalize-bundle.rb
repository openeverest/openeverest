#!/usr/bin/env ruby

require 'base64'
require 'json'
require 'open3'
require 'yaml'

csv_path, primary_image, primary_image_digest, logo_path, samples_dir, previous_version = ARGV

if [csv_path, primary_image, primary_image_digest, logo_path, samples_dir].any?(&:nil?)
  warn 'Usage: finalize-bundle.rb <csv> <primary-image> <primary-image-digest> <logo> <samples-dir> [previous-version]'
  exit 1
end

def resolve_digest(image)
  return image if image.include?('@sha256:')

  _stdout, stderr, status = Open3.capture3(
    'docker', 'buildx', 'imagetools', 'inspect', image,
    '--format', '{{.Manifest.Digest}}',
  )
  unless status.success?
    warn "Cannot resolve digest for #{image}: #{stderr}"
    exit 1
  end

  digest = _stdout.strip
  unless digest.match?(/\Asha256:[0-9a-f]{64}\z/)
    warn "Invalid digest returned for #{image}: #{digest.inspect}"
    exit 1
  end

  "#{image.sub(/:[^\/]+$/, '')}@#{digest}"
end

primary_repository = primary_image.sub(/:[^\/]+$/, '')
bootstrap_image = 'docker.io/bitnami/kubectl@sha256:0f8dfc72d1fd8731347148ad1cb821c5053af1defea41d1500b37e5af9d61316'
csv = YAML.load_file(csv_path)
csv['spec']['replaces'] = "openeverest.v#{previous_version}" unless previous_version.to_s.empty?
csv['spec']['maturity'] = if csv.dig('spec', 'version').to_s.include?('-alpha')
                            'alpha'
                          elsif csv.dig('spec', 'version').to_s.include?('-beta') ||
                                csv.dig('spec', 'version').to_s.include?('-rc')
                            'beta'
                          else
                            'stable'
                          end
csv['metadata']['annotations']['containerImage'] = primary_image_digest
csv['metadata']['labels'] ||= {}
csv['metadata']['labels']['operatorframework.io/arch.amd64'] = 'supported'
csv['metadata']['labels']['operatorframework.io/arch.arm64'] = 'supported'

if File.file?(logo_path)
  csv['spec']['icon'] = [
    {
      'base64data' => Base64.strict_encode64(File.binread(logo_path)),
      'mediatype' => 'image/png',
    },
  ]
end

provided_apis = (csv.dig('spec', 'customresourcedefinitions', 'owned') || []).map do |definition|
  group = definition['name'].split('.', 2).last
  [group, definition['version'], definition['kind']]
end

examples = Dir[File.join(samples_dir, '*.yaml')].sort.map do |path|
  begin
    document = YAML.load_file(path)
    next unless document.is_a?(Hash) && document['apiVersion'] && document['kind']

    group, version = document['apiVersion'].split('/', 2)
    document if provided_apis.include?([group, version, document['kind']])
  rescue Psych::SyntaxError => error
    warn "#{path}: #{error.message}"
    exit 1
  end
end.compact
csv['metadata']['annotations']['alm-examples'] = JSON.generate(examples)

permissions = csv.dig('spec', 'install', 'spec') || {}
controller_rules = %w[permissions clusterPermissions].flat_map do |permission_type|
  (permissions[permission_type] || [])
    .select { |entry| entry['serviceAccountName'] == 'everest-controller-manager' }
    .flat_map { |entry| entry['rules'] || [] }
end

required_permissions = [
  ['', 'configmaps', 'create'],
  ['', 'configmaps', 'get'],
  ['', 'secrets', 'create'],
  ['', 'secrets', 'get'],
  ['admissionregistration.k8s.io', 'validatingadmissionpolicies', 'create'],
  ['admissionregistration.k8s.io', 'validatingadmissionpolicies', 'get'],
  ['admissionregistration.k8s.io', 'validatingadmissionpolicybindings', 'create'],
  ['admissionregistration.k8s.io', 'validatingadmissionpolicybindings', 'get'],
  ['backup.openeverest.io', 'backupstorageclasses', 'create'],
  ['backup.openeverest.io', 'backupstorageclasses', 'get'],
]

missing = required_permissions.reject do |group, resource, verb|
  controller_rules.any? do |rule|
    (rule['apiGroups'] || []).any? { |candidate| candidate == group || candidate == '*' } &&
      (rule['resources'] || []).any? { |candidate| candidate == resource || candidate == '*' } &&
      (rule['verbs'] || []).any? { |candidate| candidate == verb || candidate == '*' }
  end
end

unless missing.empty?
  missing_list = missing.map { |entry| entry.join('/') }.join(', ')
  warn "Controller bootstrap permissions are incomplete: #{missing_list}"
  exit 1
end

plugin_permissions = (permissions['clusterPermissions'] || []).find do |entry|
  entry['serviceAccountName'] == 'openeverest-plugin-hub-installer'
end
unless (plugin_permissions && plugin_permissions['rules'] || []).any? do |rule|
  rule['apiGroups']&.include?('*') &&
    rule['resources']&.include?('*') &&
    rule['verbs']&.include?('*')
end
  warn 'Plugin Hub installer permissions are incomplete'
  exit 1
end

deployments = csv.dig('spec', 'install', 'spec', 'deployments') || []
controller = deployments.find { |deployment| deployment['name'] == 'everest-controller' }
unless controller
  warn 'Controller deployment is missing'
  exit 1
end

pod_spec = controller.dig('spec', 'template', 'spec')
pod_spec['initContainers'] ||= []
pod_spec['initContainers'].reject! { |container| container['name'] == 'bootstrap-state' }
pod_spec['initContainers'].unshift(
  'name' => 'bootstrap-state',
  'image' => bootstrap_image,
  'command' => ['/bin/sh', '-ec'],
  'args' => [
    <<~'SCRIPT',
      namespace="$POD_NAMESPACE"

      if ! kubectl get secret everest-jwt --namespace "$namespace" >/dev/null 2>&1; then
        openssl genrsa -traditional 4096 > /tmp/id_rsa 2>/dev/null
        kubectl create secret generic everest-jwt \
          --namespace "$namespace" \
          --from-file=id_rsa=/tmp/id_rsa \
          --dry-run=client -o yaml | kubectl apply -f -
      fi

      if ! kubectl get secret everest-accounts --namespace "$namespace" >/dev/null 2>&1; then
        password="$(openssl rand -base64 48 | tr -d '\n')"
        cat > /tmp/users.yaml <<EOF
      admin:
        passwordHash: ${password}
        enabled: true
        capabilities:
          - login
      EOF
        kubectl create secret generic everest-accounts \
          --namespace "$namespace" \
          --from-file=users.yaml=/tmp/users.yaml \
          --dry-run=client -o yaml | kubectl apply -f -
        kubectl annotate secret everest-accounts \
          --namespace "$namespace" \
          insecure-password/admin=true \
          --overwrite
      fi

      if ! kubectl get configmap everest-settings --namespace "$namespace" >/dev/null 2>&1; then
        kubectl create configmap everest-settings --namespace "$namespace"
      fi

      if ! kubectl get configmap everest-rbac --namespace "$namespace" >/dev/null 2>&1; then
        kubectl create configmap everest-rbac \
          --namespace "$namespace" \
          --from-literal=enabled=false \
          --from-literal=policy.csv='g, admin, role:admin'
      fi
    SCRIPT
  ],
  'env' => [
    {
      'name' => 'POD_NAMESPACE',
      'valueFrom' => {
        'fieldRef' => {
          'fieldPath' => 'metadata.namespace',
        },
      },
    },
  ],
)

related_images = {}
deployments.each do |deployment|
  pod_spec = deployment.dig('spec', 'template', 'spec') || {}
  containers = (pod_spec['initContainers'] || []) + (pod_spec['containers'] || [])
  containers.each do |container|
    original = container['image']
    next unless original

    pinned = if original.sub(/:[^\/]+$/, '') == primary_repository
               primary_image_digest
             else
               resolve_digest(original)
             end
    container['image'] = pinned
    related_images[pinned.sub(/@sha256:.*$/, '').split('/').last] = pinned
  end
end

csv['spec']['relatedImages'] = related_images.sort.map do |name, image|
  {
    'name' => name.gsub(/[^A-Za-z0-9_.-]/, '-'),
    'image' => image,
  }
end

File.write(csv_path, YAML.dump(csv))
