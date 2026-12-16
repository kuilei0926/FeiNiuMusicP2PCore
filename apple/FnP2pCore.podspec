Pod::Spec.new do |s|
  s.name = 'FnP2pCore'
  s.version = '1.0.0'
  s.summary = 'Independent FN P2P transport built from the shared Go source.'
  s.homepage = 'https://github.com/quic-go/quic-go'
  s.license = { :type => 'Private' }
  s.author = 'FeiNiuMusic contributors'
  s.source = { :path => '.' }
  s.platform = :ios, '15.0'
  s.vendored_frameworks = 'Fnp2p.xcframework'
  s.static_framework = true
  s.module_name = 'Fnp2p'
end
