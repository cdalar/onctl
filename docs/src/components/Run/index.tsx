import type { ReactNode } from 'react';
import Heading from '@theme/Heading';
import styles from './styles.module.css';

const STEPS = [
  {
    title: 'A VM of its own',
    text: 'The agent gets a fresh VM with a kernel of its own, and a clone of your repository on a new branch. Its shell and file tools are in there, not on your machine.',
  },
  {
    title: 'It works, you don\u2019t wait',
    text: 'Attach and talk to it, or leave it a task. Run as many as your host has room for. On Firecracker, a session idle for 10 minutes is paused with its memory, and resumes in about 2 seconds.',
  },
  {
    title: 'You get a pull request',
    text: 'The work comes back as a branch or a pull request on GitHub or Azure DevOps. Only you merge it.',
  },
];

export default function Run(): ReactNode {
  return (
    <section className={styles.section}>
      <div className="container">
        <Heading as="h2" id="run">From a task to a pull request</Heading>
        <ol className={styles.steps}>
          {STEPS.map((s) => (
            <li key={s.title}>
              <Heading as="h3">{s.title}</Heading>
              <p>{s.text}</p>
            </li>
          ))}
        </ol>
      </div>
    </section>
  );
}
