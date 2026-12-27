package fleet

// view is something the hub watches on this server.
type view struct {
	watch Watch
	feed  *Feed
	stop  func()
}

// views are those of one connection. Only the goroutine that writes to it
// uses them.
type views struct {
	agent *Agent
	send  func(message) error
	open  map[string]*view
}

func (v *views) allows(w Watch) bool { return v.agent.Link().Allow.Allows(w.What) }

// request carries out what the hub asks for. Unknown types are ignored.
func (v *views) request(m message) error {
	switch {
	case m.Type == typeUnwatch:
		v.end(m.ID)
	case m.Type == typeWatch && m.Watch != nil && v.open[m.ID] == nil:
		refuse := func(reason string) error { return v.send(message{Type: typeEnd, ID: m.ID, Reason: reason}) }
		if !v.allows(*m.Watch) || v.agent.source == nil {
			return refuse(EndDenied)
		}
		if len(v.open) >= maxWatches {
			return refuse(EndBusy)
		}
		feed, stop := v.agent.source(*m.Watch)
		if feed == nil {
			return refuse(EndGone)
		}
		v.open[m.ID] = &view{watch: *m.Watch, feed: feed, stop: stop}
		return v.sendParts()
	}
	return nil
}

func (v *views) end(id string) {
	if x := v.open[id]; x != nil {
		x.stop()
		delete(v.open, id)
	}
}

// recheck ends what is not allowed any more.
func (v *views) recheck() error {
	for id, x := range v.open {
		if v.allows(x.watch) {
			continue
		}
		v.end(id)
		if err := v.send(message{Type: typeEnd, ID: id, Reason: EndDenied}); err != nil {
			return err
		}
	}
	return nil
}

func (v *views) sendParts() error {
	for id, x := range v.open {
		entries, missed := x.feed.Take(partBytes)
		if len(entries) == 0 && missed == 0 {
			continue
		}
		if err := v.send(message{Type: typeFeed, ID: id, Entries: entries, Missed: missed}); err != nil {
			return err
		}
	}
	return nil
}

func (v *views) close() {
	for id := range v.open {
		v.end(id)
	}
}
