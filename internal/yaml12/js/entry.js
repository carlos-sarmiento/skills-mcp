// Source of ../yaml.bundle.js; rebuild with `go generate ./internal/yaml12`.
// Exposes the yaml package (eemeli/yaml, the parser agent clients use) to goja.
import { parseDocument } from 'yaml'
import pkg from 'yaml/package.json' with { type: 'json' }

globalThis.yaml12 = {
  version: pkg.version,
  // Returns one message per YAML 1.2 error; an empty list means valid.
  check(src) {
    const doc = parseDocument(src, { version: '1.2', prettyErrors: true, uniqueKeys: true })
    // prettyErrors appends " at line N, column M:" and a source excerpt;
    // keep the first line of the message only.
    return doc.errors.map((e) => e.message.split('\n')[0].replace(/:$/, ''))
  },
}
