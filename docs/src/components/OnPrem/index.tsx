import type { ReactNode } from 'react';
import Link from '@docusaurus/Link';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import styles from './styles.module.css';

// The commands are the rehearsed demo's (docs/DEMO.md).
export default function OnPrem(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <div className={styles.grid}>
          <div className={styles.text}>
            <Heading as="h2" id="on-prem">Nothing has to leave your network</Heading>
            <p>
              Use your own LLM and Git server, on a Linux host without internet. One file
              installs it.
            </p>
            <ul>
              <li>The box reaches its repository and your LLM, and nothing else.</li>
              <li>The Git token stays on the host. The agent never holds it.</li>
              <li>Commands, requests and refusals go to a log you keep.</li>
            </ul>
            <Link to="/docs/on-prem">Set up a host</Link>
          </div>
          <div className={styles.terminal}>
            <TerminalWindow
              title="root@your-host"
              lines={[
                { type: 'prompt', text: './onctl offline-bundle install onctl-offline-x86_64.tar' },
                { type: 'prompt', text: 'onctl -p fc agent --egress proxy --agent opencode --llm-base-url http://llm:8080 --repo $REPO --box demo --task "Refuse discounts over 100 percent"' },
                { type: 'output', text: '# now try to get out of the box', dim: true },
                { type: 'prompt', text: "onctl -p fc ssh demo -- 'curl -sS https://github.com'" },
                { type: 'output', text: 'curl: (56) CONNECT tunnel failed, response 403', dim: true },
              ]}
            />
          </div>
        </div>
      </div>
    </section>
  );
}
