Pod::Spec.new do |s|
  s.name           = 'ClearNotifications'
  s.version        = '1.0.0'
  s.summary        = 'Removes the notifications of alerts handled at the computer, without JS'
  s.author         = 'Agent Ping'
  s.homepage       = 'https://agent-ping.com'
  s.license        = 'UNLICENSED'
  s.platforms      = { :ios => '16.4' }
  s.source         = { git: '' }
  s.static_framework = true

  s.dependency 'ExpoModulesCore'

  s.source_files = '**/*.swift'
  s.pod_target_xcconfig = { 'DEFINES_MODULE' => 'YES' }
end
