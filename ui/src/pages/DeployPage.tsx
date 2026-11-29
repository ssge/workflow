import { useRef, useState, type ChangeEvent } from 'react';
import { Link } from 'react-router';
import { apiPath } from '../api';
import { useCommand } from '../command';
import { Receipt } from '../components';

type BundleFile = { name: string; content: string };

function kind(name: string) {
  const extension = name.split('.').pop()?.toLowerCase();
  return extension === 'bpmn' ? 'BPMN process' : extension === 'dmn' ? 'DMN decision' : extension === 'form' ? 'Form' : 'Resource';
}

async function read(list: FileList | null): Promise<BundleFile[]> {
  return Promise.all([...(list ?? [])].map(async file => ({ name: file.name, content: await file.text() })));
}

// Publishing sends the complete bundle in one Deploy command; nothing is
// uploaded before "Publish version".
export function DeployPage() {
  const [files, setFiles] = useState<BundleFile[]>([]);
  const [problem, setProblem] = useState<string>();
  const replaceIndex = useRef<number | null>(null);
  const replaceInput = useRef<HTMLInputElement>(null);
  const command = useCommand('deploy');

  const merge = (current: BundleFile[], added: BundleFile[]) => {
    const next = [...current];
    for (const file of added) {
      const existing = next.findIndex(item => item.name === file.name);
      if (existing >= 0) next[existing] = file; else next.push(file);
    }
    return next;
  };
  const add = async (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.target;
    try {
      const added = await read(input.files);
      setFiles(current => merge(current, added));
      setProblem(undefined);
    } catch (error) {
      setProblem(`Could not read the file: ${error instanceof Error ? error.message : String(error)}`);
    } finally {
      input.value = '';
    }
  };
  const replace = async (event: ChangeEvent<HTMLInputElement>) => {
    const input = event.target;
    const index = replaceIndex.current;
    try {
      const [file] = await read(input.files);
      if (file && index !== null) setFiles(current => current.map((item, position) => (position === index ? file : item)));
    } finally {
      input.value = '';
      replaceIndex.current = null;
    }
  };
  const publish = () => {
    if (files.length === 0) return;
    void command.submit(apiPath('deployments'), JSON.stringify({ files }));
  };

  return (
    <section>
      <p className="crumbs"><Link to="/definitions">Definitions</Link> / Deploy</p>
      <h1>Publish a new version</h1>
      <p className="muted">Choose one BPMN file and the forms and decisions it uses. A new publish creates a version even if the content is unchanged; it never migrates existing instances.</p>
      <div className="field">
        <label htmlFor="bundle-files">Bundle files</label>
        <input id="bundle-files" type="file" multiple accept=".bpmn,.dmn,.form,.xml,.json" onChange={event => void add(event)} disabled={command.busy} />
      </div>
      <input ref={replaceInput} type="file" hidden aria-hidden="true" tabIndex={-1} onChange={event => void replace(event)} />
      {problem && <p className="error" role="alert">{problem}</p>}
      {files.length > 0 && (
        <table>
          <thead>
            <tr><th scope="col">Selected file</th><th scope="col">Type</th><th scope="col">Size</th><th scope="col">Actions</th></tr>
          </thead>
          <tbody>
            {files.map((file, index) => (
              <tr key={file.name}>
                <td>{file.name}</td>
                <td>{kind(file.name)}</td>
                <td>{new Blob([file.content]).size} bytes</td>
                <td>
                  <button type="button" className="link" disabled={command.busy} onClick={() => { replaceIndex.current = index; replaceInput.current?.click(); }}>Replace {file.name}</button>
                  {' '}
                  <button type="button" className="link" disabled={command.busy} onClick={() => setFiles(files.filter((_, position) => position !== index))}>Remove {file.name}</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <div className="toolbar">
        <button type="button" className="primary" onClick={publish} disabled={files.length === 0 || command.busy}>Publish version</button>
      </div>
      <Receipt state={command.state} onResume={command.resume} onRetry={command.retry} success={operation => {
        const result = operation.result as { processKey?: string; version?: number } | undefined;
        return result?.processKey
          ? <p>Published <Link to={`/definitions?processKey=${encodeURIComponent(result.processKey)}`}>{result.processKey} v{result.version}</Link>.</p>
          : null;
      }} />
    </section>
  );
}
