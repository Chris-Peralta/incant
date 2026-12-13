package recognizer

import "sync"

// Deferrer is implemented by recognizers that finish some results off
// the audio path, so a slow decode never stalls listening. Results still
// come in the order spoken: one being decoded holds back those after it.
type Deferrer interface {
	// Done receives when a result is ready; Accept returns it, even
	// given no samples.
	Done() <-chan struct{}
	// Flush waits for every result begun and returns those not yet
	// returned.
	Flush() []Result
}

// AcceptAll is Accept that waits for the results of what it heard, for
// input that can wait, such as a file.
func AcceptAll(r Recognizer, samples []float32) ([]Result, error) {
	out, err := r.Accept(samples)
	if d, ok := r.(Deferrer); ok && err == nil {
		out = append(out, d.Flush()...)
	}
	return out, err
}

// results queues a recognizer's results in the order spoken, and decodes
// the deferred ones on a goroutine of its own, one at a time.
type results struct {
	jobs  chan *later
	ready chan struct{}
	queue []*later // touched only by the listening goroutine
	wg    sync.WaitGroup
}

// later is a result that may still be decoding. Its apply, if any, runs
// on the listening goroutine when the result is taken.
type later struct {
	run   func() ([]Result, func())
	done  chan struct{}
	res   []Result
	apply func()
}

func newResults() *results {
	q := &results{jobs: make(chan *later, 64), ready: make(chan struct{}, 1)}
	q.wg.Add(1)
	go func() {
		defer q.wg.Done()
		for l := range q.jobs {
			l.res, l.apply = l.run()
			close(l.done)
			q.signal()
		}
	}()
	return q
}

// add queues results known now.
func (q *results) add(rs ...Result) {
	if len(rs) == 0 {
		return
	}
	done := make(chan struct{})
	close(done)
	q.queue = append(q.queue, &later{done: done, res: rs})
}

// later queues a result that run decodes off the audio path.
func (q *results) later(run func() ([]Result, func())) {
	l := &later{run: run, done: make(chan struct{})}
	q.queue = append(q.queue, l)
	q.jobs <- l
}

// take returns the results ready, up to the first still decoding.
func (q *results) take() []Result {
	var out []Result
	for len(q.queue) > 0 {
		select {
		case <-q.queue[0].done:
		default:
			return out
		}
		out = append(out, q.finish()...)
	}
	return out
}

// wait returns every result queued, waiting for those decoding.
func (q *results) wait() []Result {
	var out []Result
	for len(q.queue) > 0 {
		<-q.queue[0].done
		out = append(out, q.finish()...)
	}
	return out
}

func (q *results) finish() []Result {
	l := q.queue[0]
	q.queue = q.queue[1:]
	if l.apply != nil {
		l.apply()
	}
	return l.res
}

// settle waits for every result queued and applies it, keeping it to
// be taken.
func (q *results) settle() {
	for _, l := range q.queue {
		<-l.done
		if l.apply != nil {
			l.apply()
			l.apply = nil
		}
	}
}

// signal says results are ready, for a caller that is not taking them.
func (q *results) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

func (q *results) busy() bool { return len(q.queue) > 0 }

func (q *results) close() {
	q.wait()
	close(q.jobs)
	q.wg.Wait()
}
