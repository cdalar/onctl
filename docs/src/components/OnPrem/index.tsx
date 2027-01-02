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
              The sandbox works without internet. Point it at your own LLM and your own Git
              server, and the code, the prompts and the credentials stay where they are.
            </p>
            <ul>
              <li>One file installs a host: onctl, Firecracker, the VM image and the proxy.</li>
              <li>OpenCode or Claude Code, with a model you serve: llama-server or vLLM.</li>
              <li>Azure DevOps Server or GitHub. Tested on Ubuntu 24.04 and AlmaLinux 9.</li>
            </ul>
            <Link to="/docs/on-prem">Set up a host</Link>
          </div>
          <div className={styles.terminal}>
            <TerminalWindow
              title="root@your-host"
              lines={[
                { type: 'prompt', text: 'sudo ./onctl host install onctl-offline-x86_64.tar' },
                { type: 'prompt', text: 'export ONCTL_AGENT=opencode ONCTL_EGRESS=proxy ONCTL_LLM_BASE_URL=http://llm:8080' },
                { type: 'prompt', text: 'onctl -p fc board add --repo $REPO "Refuse discounts over 100 percent, and add tests"' },
                { type: 'prompt', text: 'onctl -p fc board start 1' },
                { type: 'output', text: '# meanwhile, is the token in the box?', dim: true },
                { type: 'prompt', text: "onctl -p fc ssh $BOX -- 'env | grep ADO_PAT || echo no PAT here'" },
                { type: 'output', text: 'no PAT here', dim: true },
              ]}
            />
          </div>
        </div>
      </div>
    </section>
  );
}
