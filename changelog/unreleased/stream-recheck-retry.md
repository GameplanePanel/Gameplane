# Keep file transfers open after one failed access check

While a file save, upload, download or console is open, the API checks every 2.5 seconds that you still have access. One failed database or Kubernetes read during that check no longer closes the stream: the API repeats the check once. Revoked access still closes it within five seconds, and the API log now says when a check closed a stream.
