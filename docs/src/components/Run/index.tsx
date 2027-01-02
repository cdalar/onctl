import type { ReactNode } from 'react';
import Heading from '@theme/Heading';
import styles from './styles.module.css';

const STEPS = [
  {
    title: 'A task on the Board',
    text: 'A task is one line of text and a repository. Add as many as you like: each starts when the host has room for it.',
  },
  {
    title: 'A box of its own',
    text: 'The agent gets a fresh microVM, a clone of the repository on a new branch, and a harness: the instructions it works under. A session idle for 10 minutes is paused with its memory, and resumes where it was.',
  },
  {
    title: 'A pull request, and the box is gone',
    text: 'The work comes back as a pull request on GitHub or Azure DevOps. Under the pr-only harness only you merge it. The box is deleted once its work is pushed, and the conversation is kept.',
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
