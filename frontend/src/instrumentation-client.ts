import { installEditorHistory } from './lib/editor-history';

// Chromium can deliver window popstate listeners in registration order,
// even for a capture listener. Install before the app router hydrates.
installEditorHistory();
