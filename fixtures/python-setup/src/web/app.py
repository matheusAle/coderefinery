def debug_flag(env):
    if env.get("DEBUG") == "1":
        return True
    return False


class App:
    def __init__(self, env):
        self.debug = debug_flag(env)
        self.routes = {}

    def route(self, path, handler):
        if path == "":
            raise ValueError("empty path")
        self.routes[path] = handler

    def get(self, path):
        handler = self.routes.get(path)
        if handler is None:
            return 404
        return handler()
