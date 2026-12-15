// Aggregate entry point so the documented `node ui/lib/*.test.mjs` command runs
// every pure-helper test: Node executes only the first file named on its
// command line, and this file imports the rest.
//
// Run directly with:
//   node ui/lib/00-all.test.mjs
import './drafts.test.mjs'
import './hubModel.test.mjs'
import './hubPolish.test.mjs'
import './connectionModel.test.mjs'
import './logModel.test.mjs'
