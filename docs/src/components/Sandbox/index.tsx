import type { ReactNode } from 'react';
import Link from '@docusaurus/Link';
import Heading from '@theme/Heading';
import styles from './styles.module.css';

// What holds on which provider is said in each item: the VM is on every
// provider, the proxy on Firecracker (-p fc) with --egress proxy.
const LAYERS = [
  {
    title: 'A kernel of its own',
    text: 'Each agent runs in a microVM: Firecracker or Cloud Hypervisor on Linux, Apple container on a Mac. Its shell and file tools are in there, so it needs no permission prompts and can\u2019t touch your machine.',
  },
  {
    title: 'Only the network you allow',
    text: 'On Firecracker with the proxy on, the VM reaches one address: the proxy on its host. That lets through the task\u2019s repository and its LLM, and refuses the rest, other repositories on the same server included.',
  },
  {
    title: 'No credentials inside',
    text: 'The Git token and the LLM key stay on the host. The proxy adds them to the requests it lets through, so a prompt injection finds nothing in the VM to steal.',
  },
  {
    title: 'A log the agent can\u2019t edit',
    text: 'The proxy records every request and every refusal, outside the VM. On the Board, a task\u2019s details show its own lines, with denials in red.',
  },
];

export default function Sandbox(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <div className={styles.text}>
          <Heading as="h2" id="sandbox">What the agent can&apos;t do</Heading>
          <p>
            An agent that works on its own needs a shell, your code and credentials. On your
            laptop it gets everything else too. onctl puts it in a VM, and puts a proxy between
            that VM and the network.
          </p>
        </div>

        <div className={styles.diagram} role="img" aria-label="The agent runs in a microVM with no credentials. Its only way out is sandbox-proxy on the host, which adds the credentials and lets through the Git server and the LLM. Everything else is refused and logged.">
          <div className={styles.host}>
            <span className={styles.label}>your host</span>
            <div className={styles.vm}>
              <span className={styles.label}>microVM</span>
              <strong>the agent</strong>
              <span>a clone of your repository</span>
              <span>no credentials</span>
            </div>
            <span className={styles.arrow} aria-hidden="true" />
            <div className={styles.proxy}>
              <span className={styles.label}>sandbox-proxy</span>
              <strong>the only way out</strong>
              <span>adds the credentials</span>
              <span>writes the audit log</span>
            </div>
          </div>
          <span className={styles.arrow} aria-hidden="true" />
          <ul className={styles.targets}>
            <li>the task&apos;s repository</li>
            <li>its LLM</li>
            <li className={styles.denied}>everything else</li>
          </ul>
        </div>

        <ol className={styles.layers}>
          {LAYERS.map((l) => (
            <li key={l.title}>
              <Heading as="h3">{l.title}</Heading>
              <p>{l.text}</p>
            </li>
          ))}
        </ol>

        <p className={styles.note}>
          The proxy is <Link to="https://github.com/cdalar/sandbox-proxy">sandbox-proxy</Link>,
          open source as onctl is. It is off until you turn it on: <code>--egress proxy</code>,
          or Network in Settings. A harness&apos;s rules are instructions to the agent; the VM and
          the proxy are the locks.
        </p>
      </div>
    </section>
  );
}
