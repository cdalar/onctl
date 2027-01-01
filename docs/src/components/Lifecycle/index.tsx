import type { ReactNode } from 'react';
import Link from '@docusaurus/Link';
import Heading from '@theme/Heading';
import TerminalWindow from '@site/src/components/TerminalWindow';
import styles from './styles.module.css';

export default function Lifecycle(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <div className={styles.grid}>
          <div className={styles.text}>
            <Heading as="h2" id="vms">It's a VM tool too</Heading>
            <p>
              The same command makes plain VMs: Firecracker and Cloud Hypervisor on Linux,
              Apple containers on a Mac, and hosted boxes.{' '}
              <Link to="/docs/getting-started">What each one needs</Link>
            </p>
          </div>
          <div className={styles.terminal}>
            <TerminalWindow
              title="~/onctl"
              lines={[
                { type: 'prompt', text: 'onctl create -n my-box -p fc' },
                { type: 'output', text: 'Server IP: 172.16.0.2', dim: true },
                { type: 'prompt', text: 'onctl ssh my-box' },
                { type: 'output', text: 'root@my-box:~#', dim: true },
                { type: 'prompt', text: 'onctl ls' },
                { type: 'output', text: 'CLOUD  NAME    PUBLIC IP     STATE', dim: true },
                { type: 'output', text: 'fc     my-box  172.16.0.2    running', dim: true },
                { type: 'prompt', text: 'onctl destroy my-box' },
                { type: 'output', text: 'my-box destroyed.', dim: true },
              ]}
            />
          </div>
        </div>
      </div>
    </section>
  );
}
