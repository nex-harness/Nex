const path = require('path');
const { getDefaultConfig } = require('expo/metro-config');

const projectRoot = __dirname;
const sharedRoot = path.resolve(projectRoot, '../shared');

const config = getDefaultConfig(projectRoot);

// Watch the sibling @nex/shared workspace package
config.watchFolders = [sharedRoot];

// Resolve @nex/shared and prevent duplicate node_modules lookups
config.resolver.nodeModulesPaths = [path.resolve(projectRoot, 'node_modules')];
config.resolver.extraNodeModules = {
  '@nex/shared': path.resolve(sharedRoot, 'src'),
};

module.exports = config;
